/** 解法对比只按需请求两次普通作答。不把代码写入地址、离线副本或导师上下文，离开对照区即丢弃。 */
import { useEffect, useMemo, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { lockEvent } from './studyWorkspace'
import { errText, formatDuration, GRADE_LABEL } from './shared'
import type { PracticeAttempt } from './api'

type Index = { scope: string; items: { id: string; at: string; grade: string }[] }
type Pair = [PracticeAttempt, PracticeAttempt]
type Line = { before?: number; after?: number; text: string }

/** differences 接收两段代码，返回保留行号、空行与缩进的最短增删序列。超大文本返回空值，交由原文视图完整展示。 */
export function differences(before: string, after: string): Line[] | undefined {
  const a = before ? before.replace(/\r\n/g, '\n').split('\n') : []
  const b = after ? after.replace(/\r\n/g, '\n').split('\n') : []
  // 限制动态规划矩阵和渲染行数，防止超长提交耗尽内存。只在行末统一换行符，不能删掉有语义的缩进。
  if (a.length + b.length > 3000 || a.length * b.length > 1000000) return
  const table = Array.from({ length: a.length + 1 }, () => new Uint16Array(b.length + 1))
  for (let i = a.length - 1; i >= 0; i--) {
    for (let j = b.length - 1; j >= 0; j--) {
      table[i][j] = a[i] === b[j] ? table[i + 1][j + 1] + 1 : Math.max(table[i + 1][j], table[i][j + 1])
    }
  }
  const lines: Line[] = []
  let i = 0, j = 0
  // 相同代价先列移除行再列新增行，使重复代码段的对比方向固定。
  while (i < a.length || j < b.length) {
    if (i < a.length && j < b.length && a[i] === b[j]) {
      lines.push({ before: i + 1, after: j + 1, text: a[i] })
      i++; j++
    } else if (j === b.length || i < a.length && table[i + 1][j] >= table[i][j + 1]) {
      lines.push({ before: i + 1, text: a[i] })
      i++
    } else {
      lines.push({ after: j + 1, text: b[j] })
      j++
    }
  }
  return lines
}

/** Summary 接收单次记录和左右标识，返回当时的辅助、用时、思路与证据。旧记录未提供运行摘要时不推断独立通过。 */
function Summary({ row, side }: { row: PracticeAttempt; side: string }) {
  const run = row.assessment?.run
  return <section className="min-w-0 space-y-1 break-words rounded-lg border border-hairline p-3 text-xs">
    <strong>{side} · {row.mode === 'retest' ? '独立复测' : '普通训练'} · {GRADE_LABEL[row.grade] || row.grade}</strong>
    <p>{row.duration_s ? formatDuration(row.duration_s) : '无用时记录'} · {row.used_answer ? '已看答案' : row.hints_used ? '提示等级 ' + row.hints_used : '未记录辅助'}</p>
    <p>{!run ? '未验证' : run.result === 'compile' ? '编译未通过' : (run.samples ? '含题面样例' : '仅自定义用例') + ' · 通过 ' + run.passed + '/' + run.total}</p>
    <p className="max-h-36 overflow-auto whitespace-pre-wrap">{row.notes || '未写思路笔记'}</p>
  </section>
}

/** Comparison 接收两份同题记录，返回代码差异及原文切换。版本缺失或变化时仅供复盘，不判断能力提升。 */
function Comparison({ pair }: { pair: Pair }) {
  const [a, b] = pair
  const [original, toggle] = useState(false)
  const lines = useMemo(() => differences(a.code, b.code), [a, b])
  const from = a.assessment?.run?.version, to = b.assessment?.run?.version
  const inserted = lines?.filter(line => !line.before).length
  const removed = lines?.filter(line => !line.after).length
  return <div className="space-y-3">
    <div className="grid min-w-0 gap-2 sm:grid-cols-2"><Summary row={a} side="甲" /><Summary row={b} side="乙" /></div>
    <p className="text-xs text-muted">{!from || !to ? '缺少题目版本，无法判断验证条件是否相同。' : from === to ? '题目版本相同，自定义用例可能不同。' : '题目版本已变化，请分别核对验证条件。'}</p>
    {lines ? <div className="flex flex-wrap items-center justify-between gap-2">
      <span>{inserted || removed ? '新增 ' + inserted + ' 行 · 移除 ' + removed + ' 行' : a.code ? '两份代码相同' : '两次均未提交代码'}</span>
      <button className="ui-btn ui-btn-sm" onClick={() => toggle(!original)}>{original ? '查看逐行差异' : '并排查看原文'}</button>
    </div> : <Notice>代码较长，已切换为原文对照。</Notice>}
    {original || !lines ? <div className="grid min-w-0 gap-2 sm:grid-cols-2">
      {pair.map((item, i) => <div key={item.id} className="min-w-0"><strong>{i ? '乙' : '甲'}</strong>
        <pre className="max-h-80 overflow-auto rounded-lg bg-surface-subtle p-2 text-xs">{item.code || '没有代码'}</pre></div>)}
    </div> : <pre aria-label="逐行差异" className="max-h-80 overflow-auto rounded-lg bg-surface-subtle text-xs leading-6">
      {lines.map((line, i) => <span key={i} className={'block w-max min-w-full px-2 ' + (!line.before ? 'bg-emerald-500/15' : !line.after ? 'bg-red-500/15' : '')}>
        <span className="select-none text-muted">{String(line.before ?? '').padStart(4)} {String(line.after ?? '').padStart(4)} {!line.before ? '+' : !line.after ? '−' : ' '} </span>{line.text}
      </span>)}
    </pre>}
  </div>
}

/** Picker 接收题目标识，返回只在本次弹窗存活的选择器。关闭、改选或同步刷新时取消读取，迟到响应不能恢复已撤回的代码。 */
function Picker({ slug }: { slug: string }) {
  const path = '/api/practice/problems/' + encodeURIComponent(slug) + '/solutions'
  const [index, show] = useState<Index>()
  const [left, first] = useState(''), [right, second] = useState('')
  const [pair, compare] = useState<Pair>()
  const [error, fail] = useState('')
  useEffect(() => {
    const request = new AbortController()
    api<Index>(path, { cache: 'no-store', signal: request.signal }).then(data => {
      if (request.signal.aborted) return
      first(data.items[0]?.id ?? '')
      second(data.items.at(-1)?.id ?? '')
      show(data)
    }).catch(e => { if (!request.signal.aborted) fail(errText(e, '无法读取作答目录')) })
    return () => request.abort()
  }, [path])
  useEffect(() => {
    if (!index || !left || !right || left === right) return
    const request = new AbortController()
    fail('')
    api<Pair>(path + '?' + new URLSearchParams({ left, right }), {
      headers: { 'X-Practice-Scope': index.scope }, cache: 'no-store', signal: request.signal,
    }).then(rows => {
      if (!request.signal.aborted) compare(rows)
    }).catch(e => { if (!request.signal.aborted) fail(errText(e, '无法读取选定解法')) })
    return () => request.abort()
  }, [path, index, left, right])
  return <div className="min-w-0 space-y-3 text-sm">
    {error && <Notice tone="error">{error}</Notice>}
    {!index ? !error && <p>正在核对历史作答…</p> : index.items.length < 2 ? <p>至少需要两次已保存的普通作答或复测。面试记录不参与对比。</p> : <>
      <div className="grid min-w-0 gap-2 sm:grid-cols-2">
        {[left, right].map((id, i) => <label key={i} className="min-w-0">{i ? '乙 · 对照版本' : '甲 · 起始版本'}
          <select className="ui-select block w-full" value={id} onChange={e => {
            compare(undefined); fail('')
            if (i) second(e.target.value)
            else first(e.target.value)
          }}>
            {index.items.map((item, n) => <option key={item.id} value={item.id}>{n + 1} · {new Date(item.at).toLocaleString('zh-CN')} · {GRADE_LABEL[item.grade] || item.grade}</option>)}
          </select>
        </label>)}
      </div>
      {left === right ? <p>请选择两次不同的作答。</p> : pair && pair[0].id === left && pair[1].id === right ? <Comparison pair={pair} /> : !error && <p>读取所选解法中…</p>}
    </>}
  </div>
}

/** SolutionComparison 接收题目标识和同步刷新号，返回独立于做题区的对照入口。身份失效立即卸载，读取失败可关闭后重试。 */
export function SolutionComparison({ slug, rev }: { slug: string; rev: number }) {
  const [open, toggle] = useState(false)
  useEffect(() => {
    if (!open) return
    /** close 无参数，清除当前视图和待处理的本机请求，无返回值或外部错误。 */
    function close() { toggle(false) }
    window.addEventListener(lockEvent, close)
    window.addEventListener('dashbord:logout', close)
    return () => { window.removeEventListener(lockEvent, close); window.removeEventListener('dashbord:logout', close) }
  }, [open])
  return <>
    <button className="ui-btn ui-btn-sm" onClick={() => toggle(true)}>对比历史解法</button>
    {open && <Dialog open title="对比历史解法" description="默认展示最早与最近的普通作答。选择只影响本页，不更改草稿和评分。" onClose={() => toggle(false)}>
      <Picker key={slug + '/' + rev} slug={slug} />
    </Dialog>}
  </>
}
