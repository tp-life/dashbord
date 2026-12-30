/** 从本人已解锁的阅读副本制作训练题。节选、试答、模型结果和待确认请求只在内存，不进设备队列、同步或备份。 */
import { useState } from 'react'
import { Notice } from './runtime'
import { useVariationPublication } from './useVariationPublication'
import type { Item } from './materials'
import { VariationStudio, type ReadingSeed } from './VariationStudio'

type Props = { item: Item; lines: string[]; first: number; line: number; workspace: ReadingSeed['workspace'] }

/** ReadingPractice 接收当前书目 item、设备分行 lines、原起始行 first、选中行 line 和工作区 workspace。
 * 返回显式选段及发布表单，校验失败保留输入。阅读游标和出题范围分别维护，翻页不会扩大已选范围。
 */
export function ReadingPractice({ item, lines, first, line, workspace }: Props) {
  const [open, toggle] = useState(false)
  const [from, start] = useState(0)
  const [to, end] = useState(0)
  const [seed, prepare] = useState<ReadingSeed>()
  const last = first + lines.length - 1
  const valid = from >= first && to >= from && to <= last && Number.isInteger(from) && Number.isInteger(to)
  const text = open && valid && !seed ? lines.slice(from - first, to - first + 1).join('\n').trim() : ''
  const stale = seed && (item.material !== seed.id || item.heads.join() !== seed.heads.join())

  const { save, count, error, report, busy } = useVariationPublication(workspace, !!seed && !stale)

  /** close 无参数，丢弃未发布内容并卸载导师授权面板，无返回值。已确认写入的题目继续保留。 */
  function close() {
    prepare(undefined); toggle(false); report('')
  }

  return <div className="min-w-0 space-y-2">
    {count > 0 && <p role="status">已发布 {count} 题，可在「训练 → 组建训练」按资料选题。</p>}
    {!open ? <button className="ui-btn ui-btn-sm" onClick={() => { start(line); end(line); toggle(true) }}>从选段出题</button> :
      <fieldset className="min-w-0 space-y-2" disabled={busy}>
        {stale ? <><Notice tone="warn">书目已更新，旧选段不能继续出题。请核对后重新选择。</Notice>
          <button className="ui-btn ui-btn-sm" onClick={close}>重新选段</button></> : seed ? <>
          <p className="break-words">{item.value.title} · {item.value.source.edition || '未标版本'} · 第 {from} 至 {to} 行</p>
          <p className="text-xs text-muted">确认发布后，题目、答案、提示、依据及书目编号、版本和行号随学习同步备份。题目中引用的原文也会保存。</p>
          <VariationStudio source={seed} save={save} close={close} />
          {error && <Notice tone="error">{error}</Notice>}
        </> : <>
          <div className="flex flex-wrap items-end gap-2">
            <label>出题起始行<input className="ui-input block w-24" type="number" min={first} max={last} value={from || ''} onChange={e => start(Number(e.target.value))} /></label>
            <label>出题结束行<input className="ui-input block w-24" type="number" min={first} max={last} value={to || ''} onChange={e => end(Number(e.target.value))} /></label>
            <button className="ui-btn ui-btn-sm" onClick={() => { start(line); end(line) }}>使用当前行</button>
          </div>
          {text && Array.from(text).length <= 4000 ? <>
            <p className="max-h-36 overflow-auto whitespace-pre-wrap break-words rounded-lg border border-hairline p-2">{text}</p>
            <button className="ui-btn ui-btn-primary" onClick={() => prepare({ reading: { from, to }, text, id: item.material, heads: item.heads, workspace })}>准备出题</button>
          </> : <p>请在第 {first} 至 {last} 行之间选择 1 至 4000 字正文。</p>}
          <button className="ui-btn ui-btn-sm" onClick={close}>取消选段</button>
          <p className="text-xs text-muted">准备时仅在本页读取选段。可以手写一道题，也可以单独授权导师出题。</p>
        </>}
      </fieldset>}
  </div>
}
