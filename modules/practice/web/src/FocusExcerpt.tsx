/** 阅读摘录在本机预览。没有逐次确认前，原文不得进入停点、同步、备份或其他模块。 */
import { useState } from 'react'

type Props = {
  title: string; edition: string; lines: string[]; from: number; line: number; disabled: boolean
  ask?: (text: string) => boolean
  append: (value: string) => boolean
}

/** FocusExcerpt 接收资料标题和版本、已解锁的本机文本行与行号、保存锁、可选的提问与追加回调，返回摘录预览。
 * 切换起点、标题、版本或遮住原文时由父组件销毁整份预览，结束行变化时单独撤销勾选。拒绝越界与超长输入。
 */
export function FocusExcerpt({ title, edition, lines, from, line, disabled, append, ask }: Props) {
  const [opened, show] = useState(false)
  const [last, select] = useState(String(line))
  const [allowed, consent] = useState(false)
  const [error, warn] = useState('')
  const end = from + lines.length - 1
  const to = Number(last)
  const valid = Number.isInteger(to) && to >= line && to <= end
  const body = valid ? lines.slice(line - from, to - from + 1).join('\n') : ''
  const position = line === to ? '第 ' + line + ' 行' : '第 ' + line + ' 至 ' + to + ' 行'
  const value = '【摘录】' + [title, edition, position].filter(Boolean).join(' · ') + '\n' + body
  /** reset 无参数，撤销未提交的选择并收起，不修改原文、阅读进度和停点。 */
  function reset() {
    show(false)
    select(String(line))
    consent(false)
    warn('')
  }
  /** confirm 无参数，明确授权后才将精确预览追加至停点，无返回值。原笔记剩余容量不足则保留预览并提示。 */
  function confirm() {
    if (!allowed || disabled || !valid || !body.trim() || value.length > 4000) return
    if (append(value)) reset()
    else warn('未加入摘录，请检查停点剩余空间或稍后重试。')
  }
  if (!opened) return <button className="ui-btn ui-btn-sm" disabled={disabled} onClick={() => show(true)}>摘录选中行</button>
  return <section className="w-full min-w-0 space-y-2 rounded-lg border border-hairline p-3" aria-label="核对摘录">
    <label className="flex flex-wrap items-center gap-2">从第 {line} 行到
      <input type="number" aria-label="摘录结束行" className="ui-input w-24" min={line} max={end} value={last}
        onChange={e => { select(e.target.value); consent(false); warn('') }} />行
    </label>
    {!valid ? <p role="alert">结束行应在 {line} 至 {end} 之间。</p> : !body.trim() ? <p role="alert">所选范围没有正文。</p> :
      value.length > 4000 ? <p role="alert">摘录超过停点容量，请减少行数。</p> : <>
        <pre className="max-h-44 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-surface-subtle p-2 font-sans">{value}</pre>
        {ask && <div className="space-y-1 border-b border-hairline pb-2">
          <button className="ui-btn ui-btn-sm" disabled={disabled} onClick={() => { if (ask(body)) reset() }}>仅带入导师草稿</button>
          <p className="text-xs text-muted">仅带入正文，不保存到停点。预览前留在本页，发送须另行同意。</p>
        </div>}
        <label className="flex items-start gap-2">
          <input type="checkbox" aria-label="同意摘录随停点保存和同步" checked={allowed} onChange={e => consent(e.target.checked)} />
          我有权保存以上内容。确认后这些文字将随停点自动保存，可进入学习同步和备份。离线时加密暂存，联网后补交。
        </label>
        <p className="text-xs text-muted">清理本机选段不会清除已保存的摘录。另存到笔记需要再次确认。</p>
      </>}
    {error && <p role="alert" className="text-tone-error">{error}</p>}
    <div className="flex flex-wrap gap-2">
      <button className="ui-btn ui-btn-sm" onClick={reset}>取消摘录</button>
      <button className="ui-btn ui-btn-sm ui-btn-primary" disabled={!allowed || disabled || !body.trim() || value.length > 4000} onClick={confirm}>确认加入停点</button>
    </div>
  </section>
}
