/** 在线目录和独立页共用的本机选段管理区。只在用户打开时展示文字，版本更换或撤销访问后禁止将旧位置带到新书目。 */
import { useState } from 'react'
import { Notice } from './runtime'
import { errText, newID } from './shared'
import { readingBytes, sameEdition, savedLine, type LocalReading } from './readingCopy'
import { TextReader } from './ReadingText'
import type { Item } from './materials'
import type { ReadingLibrary } from './useReading'

type PanelProps = { showEmpty?: boolean; library: ReadingLibrary; items?: Item[]; goal?: string; card?: (item: Item,line: number) => void }

/** ReadingPanel 接收设备库、可选在线书目、限定目标、空列表提示开关和制卡回调，返回本机清单、清理与核对界面。清理失败时不会连带丢弃原待交操作。 */
export function ReadingPanel({ library, items, goal, card, showEmpty }: PanelProps) {
  const [opened, open] = useState('')
  const [error, report] = useState('')
  const [busy, wait] = useState(false)
  const catalog = new Map(items?.map(item => [item.material, item]))
  const files = library.files.filter(({book}) => !goal || (items ? catalog.get(book.material)?.value.links.some(l => l.goal === goal) : book.goals.includes(goal)))
  const active = files.find(f => f.book.material === opened && f.book.range)
  const live = catalog.get(opened)
  const pending = files.reduce((sum,f) => sum + f.book.pending.length,0)
  const total = files.reduce((sum,f) => sum + readingBytes(f),0)

  /** change 接收具体密文及清理、丢弃或重新提交意图，异步保存本人核对的结果。网络结果未知时禁止删除停点或更换基线。 */
  async function change(file: LocalReading, action: 'clear' | 'discard' | 'retry') {
    if (busy) return
    const { book } = file
    const latest = book.pending.at(-1)
    const item = catalog.get(book.material)
    wait(true); report('')
    try {
      if (action === 'clear') {
        const count = new Set(item?.value.links.map(link => link.goal) ?? book.goals).size
        const scope = count > 1 ? '这份选段由 ' + count + ' 个目标共用，清理后这些目标都无法离线阅读此选段。' : ''
        if (!window.confirm('清理「' + book.title + '」的本机选段？' + scope + book.pending.length + ' 条待交阅读位置仍会保留。')) return
        open('')
        await library.save(file, { ...book, range: undefined })
      } else if (book.rejected && latest) {
        // 只有确知原操作未被接受，且用户明确确认，才能丢弃被拒的一组位置或以新操作号改用最新一行。
        if (action === 'discard') {
          if (!window.confirm('放弃这份资料的 ' + book.pending.length + ' 条待交位置？请先保留需要的行号。')) return
          await library.save(file, { ...book, pending: [], rejected: undefined })
        } else if (item && sameEdition(book, item)) {
          if (!window.confirm('使用第 ' + latest.line + ' 行替换「' + (item.value.progress.resume || '未设置') + '」？这组待交记录只保留最后一行。')) return
          await library.save(file, { ...book, parents: item.heads, pending: [{ id: newID(), line: latest.line }], confirmed: savedLine(item), rejected: undefined })
        }
      }
    } catch (e) { report(errText(e,'未能更新，请核对设备副本。')) }
    finally { wait(false) }
  }
  if (!files.length && !library.broken && !library.message && !error) return showEmpty ? <p>此路线还没有本机选段。请联网后在离线路线中按目标准备资料。</p> : null
  return <div className="min-w-0 space-y-2 text-sm">
    <details className="space-y-2" open={!!goal || !items || undefined}>
      <summary className="cursor-pointer text-muted">离线阅读 · {files.filter(f => f.book.range && !f.book.suspended).length} 份 · 约 {Math.ceil(total/1024)} KiB · 待交 {pending} 条</summary>
      {files.map(file => {
        const b = file.book
        const current = catalog.get(b.material)
        const compatible = !b.suspended && (!items || sameEdition(b,current))
        const last = b.pending.at(-1)?.line ?? (current && compatible ? savedLine(current) : b.confirmed)
        return <div key={file.name} className="space-y-2 break-words rounded-lg border border-hairline p-3">
          <strong>{b.title}</strong>
          <p className="text-muted">{b.source.edition || '未标版本'} · {b.range ? '第 ' + b.range.from + ' 至 ' + (b.range.from + b.range.text.split('\n').length - 1) + ' 行' : '选段已清理'}{last && ' · 停在第 ' + last + ' 行'}</p>
          {!compatible && <p>资料已变更或不可用，旧版选段暂停展示。请在资料库核对后重新保存。</p>}
          <div className="flex flex-wrap gap-2">
            {compatible && b.range && <button className="ui-btn ui-btn-sm" onClick={() => open(b.material)}>阅读本机选段</button>}
            {b.range && <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => change(file,'clear')}>清理本机选段</button>}
          </div>
          {b.rejected && <div className="space-y-2">
            <Notice tone="warn">{b.rejected} 本机待交行号 {b.pending.map(m => m.line).join('、')}。</Notice>
            {current && compatible && <p>当前续学位置 · {current.value.progress.resume || '未设置'}</p>}
            {current && compatible && <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => change(file,'retry')}>核对后提交最后位置</button>}
            <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => change(file,'discard')}>放弃被拒的阅读位置</button>
          </div>}
        </div>
      })}
    </details>
    {!!library.broken && <Notice tone="warn">{library.broken} 份副本无法解密，原件已保留。</Notice>}
    {(library.message || error) && <Notice tone="error">{error || library.message}</Notice>}
    {!!pending && <button className="ui-btn ui-btn-sm" disabled={library.sending} onClick={library.refresh}>重试补交阅读位置</button>}
    {active && !active.book.suspended && (!items || sameEdition(active.book,live)) && <TextReader key={active.name + active.book.range!.at} library={library} file={active}
      live={live} close={() => open('')} card={card && ((item,line) => { open(''); card(item,line) })} />}
  </div>
}
