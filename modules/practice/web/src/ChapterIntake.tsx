// 先由用户选择本机纯文本并确认发送到当前工作台。预览只读，最终提交仅为所选章节保留七天执行许可和检查点。
import { useRef, useState } from 'react'
import { Dialog, Field, Notice } from './runtime'
import { errText, newID } from './shared'
import { locationOf, type Item } from './materials'
import { chapterCommand, modes, sameSource, type ChapterJob, type Mode } from './chapters'

const descriptions = {
  quick: '目录、摘要和要点摘录',
  study: '另提取知识点、前提线索，建议章节练习和问答卡',
  deep: '进一步寻找原理、争议与同主题资料，给出实战任务',
}

/** ChapterIntake 接收资料快照及最新内容、关闭与成功回调，返回范围和存储预览。读取文件失败只显示错误，绝不发送本机路径。 */
export function ChapterIntake({ initial, live, close, started }: { initial: Item; live?: Item; close: () => void; started: () => void }) {
  const [mode, setMode] = useState<Mode>('study')
  const [text, setText] = useState('')
  const [preview, setPreview] = useState<ChapterJob>()
  const [picks, setPicks] = useState<number[]>([])
  const [allow, setAllow] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const pending = useRef({ key: '', id: '' })
  const locked = useRef(false)
  const bytes = new TextEncoder().encode(text).length
  const chosen = preview?.parts?.filter((_, i) => picks.includes(i)) ?? []
  // 临时任务按每章摘录与提示的长度预留空间。编码转义、数据库索引和日志会改变实际占用，不能作为配额保证。
  const chosenBytes = chosen.reduce((sum, p) => sum + p.bytes, 0)
  const estimatedKiB = chosen.length ? 2 + Math.ceil(chosenBytes / 1024) + chosen.length * ({ quick: 3, study: 5, deep: 8 }[mode]) : 0
  const stale = live?.status !== 'active' || JSON.stringify(live.value.source) !== JSON.stringify(initial.value.source)
  /** reset 接收新文字，使上一次预览和确认立即失效，无返回值及外部错误。 */
  function reset(value: string) { setText(value); setPreview(undefined); setPicks([]); setAllow(false); setError('') }
  /** readFile 接收用户选中的文件，异步读取 UTF-8 内容。文件过长、二进制或编码错误均不替换已输入文本。 */
  async function readFile(file?: File) {
    if (!file || locked.current) return
    locked.current = true
    setBusy(true)
    try {
      if (file.size > 524288 || !/\.(txt|md|markdown)$/i.test(file.name)) throw new Error('请选择不超过 512 KiB 的 TXT 或 Markdown 文件')
      const value = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer())
      if (value.includes('\0')) throw new Error('请选择纯文本文件')
      reset(value)
    } catch { setError('读取失败，请核对文件格式、UTF-8 编码和大小') }
    finally { locked.current = false; setBusy(false) }
  }
  /** submit 接收是否启动的标志，返回异步请求任务。首次预览不创建任务，重试同一选择复用操作号，防止响应丢失导致重复执行。 */
  async function submit(start: boolean) {
    if (locked.current || stale || !allow || (start && (!preview || !picks.length || !sameSource(preview, live)))) return
    locked.current = true
    setBusy(true)
    setError('')
    try {
      const scope = { material: initial.material, mode, text }
      if (!start) {
        const result = await chapterCommand({ ...scope, action: 'preview' })
        setPreview(result)
        setPicks(result.parts?.map((_, i) => i) ?? [])
      } else {
        const key = JSON.stringify([preview?.digest, picks])
        if (key !== pending.current.key) pending.current = { key, id: newID() }
        await chapterCommand({ ...scope, action: 'start', id: pending.current.id, digest: preview?.digest, picks, confirm: true })
        started()
      }
    } catch (e) { setError(errText(e, '无法处理资料，请核对输入后重试')) }
    finally { locked.current = false; setBusy(false) }
  }
  return <Dialog mobileFullscreen wide open title="按章节拆解资料" onClose={() => { if (!busy) close() }}>
    <fieldset disabled={busy} className="min-w-0 space-y-3 break-words text-sm">
      <p className="font-medium">{initial.value.title} · {locationOf(initial.value.source) || '未登记版本'}</p>
      <Field label="拆解档位"><select aria-label="拆解档位" className="ui-select w-full" value={mode} onChange={e => { setMode(e.target.value as Mode); reset(text) }}>
        {Object.entries(modes).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
      </select></Field>
      <p className="text-muted">{descriptions[mode]}。采用本地规则，不调用模型，不访问原件链接。</p>
      <input aria-label="选择拆解文本" type="file" accept=".txt,.md,.markdown" className="w-full text-xs" onChange={e => { void readFile(e.target.files?.[0]); e.target.value = '' }} />
      <Field label="粘贴或编辑本次允许处理的内容"><textarea aria-label="拆解正文" className="ui-input h-auto w-full" rows={6} value={text}
        placeholder={'# 第一章 主题\n正文…\n# 第二章 主题\n正文…'} onChange={e => reset(e.target.value)} /></Field>
      <p className="text-xs text-muted">{bytes} / 524288 字节 · 最多 100 章。支持 Markdown 标题、中文章节名或 Chapter 1，无标题时作为一章。</p>
      <label className="flex items-start gap-2"><input type="checkbox" aria-label="允许工作台处理文本" checked={allow} onChange={e => setAllow(e.target.checked)} />
        我有权使用这些文字，允许预览和提交时把上述全文发送到当前工作台。只保存选中章节与检查点，七天后到期，可提前清理。</label>
      {stale && <Notice tone="warn">资料已变化，请重新打开核对来源。</Notice>}
      {error && <Notice tone="error">{error}</Notice>}
      {preview && <div className="space-y-2 rounded-lg bg-canvas p-3">
        <div className="flex flex-wrap items-center justify-between gap-2"><strong>章节预览 · {picks.length} / {preview.total}</strong>
          <button className="ui-btn ui-btn-sm" onClick={() => setPicks(picks.length ? [] : preview.parts!.map((_, i) => i))}>{picks.length ? '清空选择' : '全选章节'}</button></div>
        <div className="max-h-52 overflow-auto">{preview.parts?.map((p, i) => <label className="flex min-h-9 items-center gap-2" key={i}>
          <input type="checkbox" checked={picks.includes(i)} aria-label={'处理章节 ' + p.title} onChange={e => setPicks(e.target.checked ? [...picks, i].sort((a,b) => a-b) : picks.filter(n => n !== i))} />
          {p.title} · 第 {p.line} 行 {p.reused && ' · 可复用'}
        </label>)}</div>
        <p>选中正文 {chosenBytes} 字节，含目录与结果预计占用约 {estimatedKiB} KiB（不含索引和日志）。可复用 {chosen.filter(p => p.reused).length} 章。</p>
        <p>模型费用 0 元 · 外部服务接收 0 字节 · {preview.template}</p>
      </div>}
      <div className="flex flex-wrap justify-end gap-2">
        <button className="ui-btn" onClick={close}>取消</button>
        <button className="ui-btn" disabled={stale || !allow || !text.trim() || bytes > 524288} onClick={() => submit(false)}>预览章节</button>
        {preview && <button className="ui-btn ui-btn-primary" disabled={!allow || !picks.length || stale || !sameSource(preview, live)} onClick={() => submit(true)}>确认开始拆解</button>}
      </div>
    </fieldset>
  </Dialog>
}
