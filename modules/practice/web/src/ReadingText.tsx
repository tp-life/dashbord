/** 本机文本导入和阅读。只渲染纯文本，不解析 HTML、图片、远程字体或链接，避免离线阅读产生外部请求。 */
import { Extension } from './StudyExtensions'
import { useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import type { ReadingChoice } from './FocusTutor'
import { ReadingWord } from './EnglishReader'
import { ReadingPractice } from './ReadingPractice'
import { FocusExcerpt } from './FocusExcerpt'
import { Dialog, Field, Notice } from './runtime'
import { errText } from './shared'
import { locationOf, type Item } from './materials'
import { appendLine, newReading, readingBytes, savedLine, sameEdition, type LocalReading } from './readingCopy'
import type { ReadingLibrary } from './useReading'

export const maxInput = 512 * 1024
const encoder = new TextEncoder()

/** readTextFile 接收用户选择的本机文件，异步返回严格解码的纯文本。无网络操作，不保留路径，非法编码和过大文件均拒绝。 */
export async function readTextFile(file: File): Promise<string> {
  if (file.size > maxInput || !/\.(txt|md|markdown)$/i.test(file.name)) throw new Error('请选择不超过 512 KiB 的 TXT 或 Markdown 文件。')
  const text = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer())
  if (text.includes('\u0000')) throw new Error('只能保存纯文本。')
  return text
}

/** PrepareText 接收打开时的资料、实时版本、设备库及关闭回调，返回选段与授权表单。文件失败、版本变化或容量不足时不替换原下载。 */
export function PrepareText({ initial, live, library, close }: { initial: Item; live?: Item; library: ReadingLibrary; close: () => void }) {
  const [text, put] = useState('')
  const [from, start] = useState(1)
  const [to, end] = useState(1)
  const [allowed, allow] = useState(false)
  const [busy, wait] = useState(false)
  const [error, report] = useState('')
  const [limit, cap] = useState(2048)
  const lines = useMemo(() => text.split('\n'), [text])
  const valid = Number.isInteger(from) && Number.isInteger(to) && from > 0 && from <= to && to <= lines.length
  const selection = valid ? lines.slice(from - 1, to).join('\n') : ''
  const old = library.files.find(f => f.book.material === initial.material)
  const pending = old?.book.pending.length ?? 0
  const stale = live?.status !== 'active' || initial.heads.join() !== live.heads.join()
  // 文件即使可在客户端打开也没有获得上传许可。选择范围变化后需要再次确认，避免授权被沿用到其他内容。
  /** replace 接收用户选择的文本，统一行尾并重置范围。超限或二进制内容只提示，无网络与存储副作用。 */
  function replace(value: string) {
    if (encoder.encode(value).length > maxInput || value.includes('\u0000')) {
      allow(false); report('只接受不超过 512 KiB 的纯文本。'); return
    }
    const normalized = value.replace(/\r\n?/g,'\n')
    put(normalized); start(1); end(normalized.split('\n').length); allow(false); report('')
  }
  /** read 接收本机选中的 File，异步按 UTF-8 严格解码。失败保留上次输入，不保存路径和文件名。 */
  async function read(file?: File) {
    if (!file || busy) return
    wait(true); allow(false)
    try {
      replace(await readTextFile(file))
    } catch { report('请选用不超过 512 KiB 的 UTF-8 TXT 或 Markdown 文件。') }
    finally { wait(false) }
  }
  /** save 无参数，按本人核对的资料版本和输入行号加密保存，异步失败保留当前表单。待交位置必须先处理，禁止替换文本后串用行号。 */
  async function save() {
    if (busy || stale || !allowed || !selection.trim() || pending) return
    if (old && !window.confirm('替换本机原选段？当前有 0 条待交阅读位置。')) return
    wait(true)
    try {
      await library.save(old, newReading(initial, { from, text: selection, at: Date.now() }), limit)
      close()
    } catch (e) { report(errText(e, '无法保存离线资料。')) }
    finally { wait(false) }
  }
  return <Dialog wide mobileFullscreen open title="准备离线阅读" onClose={close}>
    <fieldset disabled={busy} className="min-w-0 space-y-3 text-sm">
      <strong className="break-words">{initial.value.title}</strong>
      <p className="break-words text-muted">{locationOf(initial.value.source)} · 请核对原件版本。只在当前浏览器保存选段，保留原文件以便重新生成。</p>
      <input className="max-w-full" aria-label="选择离线文本" type="file" accept=".txt,.md,.markdown" onChange={e => { void read(e.target.files?.[0]); e.target.value = '' }} />
      <Field label="选择文件或粘贴原文 · UTF-8，最多 512 KiB">
        <textarea aria-label="离线阅读文本" className="ui-textarea w-full" rows={6} value={text} onChange={e => replace(e.target.value)} />
      </Field>
      <div className="flex flex-wrap items-end gap-2">
        <label>起始行<input aria-label="起始行" type="number" min={1} max={lines.length} className="ui-input block w-24" value={from || ''} onChange={e => { start(Number(e.target.value)); allow(false) }} /></label>
        <label>结束行<input aria-label="结束行" type="number" min={from} max={lines.length} className="ui-input block w-24" value={to || ''} onChange={e => { end(Number(e.target.value)); allow(false) }} /></label>
        <label>资料总上限<select aria-label="离线资料总上限" className="ui-select block" value={limit} onChange={e => cap(Number(e.target.value))}>
          {[128,512,1024,2048,4096].map(n => <option value={n} key={n}>{n} KiB</option>)}
        </select></label>
      </div>
      <p>共 {text ? lines.length : 0} 行 · 选中 {encoder.encode(selection).length} 字节 · 本机已占用约 {Math.ceil(library.files.reduce((n,f) => n+readingBytes(f),0)/1024)} KiB</p>
      {valid && selection.trim() ? <details><summary className="cursor-pointer">预览所选内容</summary><p className="max-h-48 overflow-auto whitespace-pre-wrap break-words">{selection}</p></details> : <p>请选取包含正文的有效范围。</p>}
      <label className="flex items-start gap-2"><input type="checkbox" aria-label="允许本机保存选段" checked={allowed} onChange={e => allow(e.target.checked)} />
        我有权在本机保存这些文字。仅保存选中的行，不上传正文。手动保存的行号会随资料进度同步。</label>
      <p className="text-muted">断网重开前，请在今日学习开启离线启动。</p>
      {!!pending && <Notice tone="warn">有 {pending} 条阅读位置待交，请先核对。</Notice>}
      {stale && <Notice tone="warn">资料已变化，请关闭后核对最新版本。</Notice>}
      {error && <Notice tone="error">{error}</Notice>}
      <div className="flex justify-end gap-2"><button className="ui-btn" onClick={close}>取消</button>
        <button className="ui-btn ui-btn-primary" disabled={!allowed || stale || !!pending || !selection.trim()} onClick={save}>加密保存选段</button>
      </div>
    </fieldset>
  </Dialog>
}

type ReaderProps = { file: LocalReading; library: ReadingLibrary; live?: Item; close: () => void; card?: (item: Item, line: number) => void }

/** TextReader 接收本机文本、设备库、可选在线资料、关闭和制卡回调，返回带原行号的分页阅读器。只有手动保存才登记位置，清理正文时由上层卸载。 */
export function TextReader(props: ReaderProps) {
  return <Dialog open wide mobileFullscreen title={props.file.book.title} onClose={props.close}>
    <ReadingBody {...props} />
  </Dialog>
}

/** 专注模式标疑只传题名和行号，制卡只传行号。原文仅在单独确认摘录后进入停点，不参与制卡和自测评分。 */
type FocusOptions = {
  initialLine?: number
  pin: (line: number) => void
  ask?: (choice: ReadingChoice) => boolean
  excerpt: (value: string) => boolean
  markQuestion: (title: string, line: number) => void
  makeCard?: (line: number) => void
  disabled: boolean
  style: CSSProperties
  concealed: boolean
  toggle: () => void
}

/** ReadingBody 接收本机文件、书目、保存队列、关闭和可选制卡及专注操作，返回共用的纯文本阅读区。
 * 独立阅读弹窗和专注内嵌页使用相同的版本检查与保存策略。保存失败保留所选行，不改写原文。
 */
export function ReadingBody({ file, library, live, close, card, focus }: ReaderProps & { focus?: FocusOptions }) {
  const { book } = file
  const range = book.range!
  const lines = useMemo(() => range.text.split('\n'), [range.text])
  const end = range.from + lines.length - 1
  const last = book.pending.at(-1)?.line ?? (live ? savedLine(live) : book.confirmed)
  const prior = live ? live.value.progress.resume : book.prior
  const atOpen = useRef(prior)
  // 只在用户从专注停点进入时优先采用会话位置。后续同步变化不能抢走正在阅读的选行。
  const initial = focus?.initialLine ?? last
  const [line, select] = useState(initial && initial >= range.from && initial <= end ? initial : range.from)
  const [needle, search] = useState('')
  const [saving, wait] = useState(false)
  const [message, report] = useState('')
  const selected = useRef<HTMLButtonElement>(null)
  const offset = Math.floor((line - range.from) / 30) * 30
  const matches = useMemo(() => {
    const word = needle.trim().toLowerCase()
    const found: number[] = []
    if (word) lines.forEach((s,i) => { if (s.toLowerCase().includes(word)) found.push(i + range.from) })
    return found
  }, [lines, needle, range.from])
  // 只调整正文的内部滚动条，不能把专注计时和笔记一起滚出屏幕。
  useEffect(() => {
    const button = selected.current
    const pane = button?.parentElement
    if (!button || !pane || focus?.concealed) return
    const top = button.getBoundingClientRect().top - pane.getBoundingClientRect().top
    if (top < 0 || top + button.offsetHeight > pane.clientHeight) pane.scrollTop += top
  }, [line, focus?.concealed])
  /** mark 无参数，异步保存所选行。在线目录已变化时禁止静默覆盖，重连竞争和写入失败均保留当前选中行。 */
  async function mark() {
    if (saving || book.rejected || live && !sameEdition(book, live)) return
    // 手写停点以及阅读过程中其他设备刚更新的位置都应由用户核对，不能因本页的后台刷新被静默覆盖。
    if (!book.pending.length && prior && (last === undefined || last < range.from || last > end || prior !== atOpen.current && last !== book.confirmed) &&
      !window.confirm('确认用第 ' + line + ' 行替换原续学位置「' + prior + '」？')) return
    wait(true); report('')
    try {
      // 在线阅读需以当前屏幕所见的资料为准；已有未确认操作时必须从原父版本顺序补交。
      const base = live && !book.pending.length ? { ...book, parents: live.heads, confirmed: savedLine(live) } : book
      await library.save(file, appendLine(base, line))
      report('第 ' + line + ' 行已保存到本机。')
    } catch (e) { report(errText(e,'无法保存当前位置。')) }
    finally { wait(false) }
  }
  return <div className="min-w-0 space-y-3 text-sm">
      <p className="break-words text-muted">本机选段 · 第 {range.from} 至 {end} 行 · {book.source.edition || '未标版本'} · {new Date(range.at).toLocaleDateString()}</p>
      {focus && <div className="flex flex-wrap items-center gap-2">
        <button className="ui-btn ui-btn-sm" aria-pressed={focus.concealed} onClick={focus.toggle}>{focus.concealed ? '显示原文' : '遮住原文自测'}</button>
        <button className="ui-btn ui-btn-sm" disabled={focus.disabled} onClick={() => focus.markQuestion(live?.value.title || book.title, line)}>标疑到停点笔记</button>
        <span className="text-xs text-muted">标疑只记标题和行号</span>
        {!focus.concealed && <FocusExcerpt key={JSON.stringify([line, live?.value.title ?? book.title, book.source.edition])}
          title={live?.value.title || book.title} edition={book.source.edition || ''} lines={lines} from={range.from} line={line}
          disabled={focus.disabled} append={focus.excerpt}
          ask={focus.ask && live && sameEdition(book, live) ? text => !!focus.ask?.({
            at:range.at, passage:{ material:book.material, heads:live.heads, text },
          }) : undefined} />}
      </div>}
      {focus?.concealed ? <div role="status" className="rounded-lg border border-hairline p-5">
        合上资料，试着用自己的话解释第 {line} 行的要点。可在停点笔记中记录理解，核对后再继续。不计入成绩。
      </div> : <>
      <div className="flex flex-wrap items-center gap-2">
        <input type="search" className="ui-input min-w-0 flex-1" aria-label="选段内搜索" placeholder="选段内搜索" value={needle} onChange={e => search(e.target.value)} />
        {!!needle.trim() && <button disabled={!matches.length} className="ui-btn" onClick={() => select(matches.find(n => n > line) ?? matches[0])}>{matches.length ? '下一个 · ' + matches.length + ' 行' : '无匹配'}</button>}
        <button className="ui-btn" disabled={line <= range.from} onClick={() => select(Math.max(range.from,line-30))}>上页</button>
        <button className="ui-btn" disabled={line >= end} onClick={() => select(Math.min(end,line+30))}>下页</button>
      </div>
      <div aria-label="离线正文" style={focus?.style} className="mx-auto max-h-[45vh] overflow-auto overscroll-contain rounded-lg border border-hairline p-2">
        {lines.slice(offset, offset+30).map((value,i) => {
          const n = i + range.from + offset
          return <button key={n} aria-label={'选中第 ' + n + ' 行'} aria-pressed={n === line} ref={n === line ? selected : undefined}
            style={focus ? { fontSize: 'inherit', lineHeight: 'inherit', letterSpacing: 'inherit' } : undefined}
            className={'flex w-full items-baseline gap-3 rounded px-2 py-1 text-left leading-7 ' + (n === line ? 'bg-primary/10 text-primary' : matches.includes(n) ? 'bg-amber-500/10' : '')}
            onClick={() => select(n)}><span className="shrink-0 font-mono text-xs text-muted">{n}</span><span className="min-w-0 whitespace-pre-wrap break-words">{value || ' '}</span></button>
        })}
      </div>
      </>}
      <p>选中第 {line} 行 · {last ? '上次保存第 ' + last + ' 行' : '尚未保存阅读行号'} · 待交 {book.pending.length} 条</p>
      {!focus?.concealed && live && sameEdition(book, live) && library.publication &&
        <Extension name="english"><ReadingWord key={JSON.stringify([library.publication.scope, book.material, range.at, line])} scope={library.publication.scope}
          text={lines[line-range.from] || ''} source={[live.value.title,book.source.edition,'第 ' + line + ' 行'].filter(Boolean).join(' · ')} /></Extension>}
      {!focus?.concealed && live && sameEdition(book, live) && library.publication &&
        <ReadingPractice key={JSON.stringify([library.publication.scope, book.material, range.at])}
          item={live} lines={lines} first={range.from} line={line} workspace={library.publication} />}
      {last && (last < range.from || last > end) && <Notice tone="warn">上次保存的位置在本机选段之外，已从选段开头显示。保存新位置将替换原行号。</Notice>}
      {!!prior && !last && <p className="break-words">保存后会替换原续学位置「{prior}」。</p>}
      {book.rejected && <Notice tone="warn">请在资料库核对冲突，待交行号已保留。</Notice>}
      {message && <p role="status">{message}</p>}
      <div className="flex flex-wrap justify-end gap-2">
        <button className="ui-btn" onClick={close}>关闭阅读</button>
        {focus && <button className="ui-btn" disabled={focus.disabled} onClick={() => focus.pin(line)}>记住本次专注行号</button>}
        {focus && <button className="ui-btn" disabled={!focus.makeCard} onClick={() => focus.makeCard?.(line)}>从此行制卡</button>}
        {live && card && <button className="ui-btn" onClick={() => card(live,line)}>从此行制卡</button>}
        <button className="ui-btn ui-btn-primary" disabled={saving || !!book.rejected} onClick={mark}>保存阅读位置</button>
      </div>
    </div>
}
