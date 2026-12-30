/** 从学习目标准备离线资料。仅按本模块的稳定目标号和步骤号匹配书目，不访问外部链接、来源模块或未选择的磁盘文件。 */
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { errText } from './shared'
import { lockEvent, type StudyIdentity } from './studyWorkspace'
import { formats, locationOf, type Item, type Shelf } from './materials'
import { readingBytes, sameEdition } from './readingCopy'
import { useReading } from './useReading'
import { ReadingPanel } from './ReadingLibrary'
import { maxInput, readTextFile } from './ReadingText'
import { commitReadings, excerpt, prepareReadings, verifyMaterials, type Preview, type Selection } from './goalReadingBatch'

type Props = { canPrepare: boolean; identity: StudyIdentity; goal: string; title: string; rev: number; close: () => void }
const encoder = new TextEncoder()

/** catalog 接收工作区字符串，异步返回同一身份下的资料目录。身份撤销时锁定所有学习副本，其余失败交给页面重试。 */
async function catalog(scope: string) {
  try {
    return await api<Shelf>('/api/practice/materials', { headers: { 'X-Practice-Scope': scope }, cache: 'no-store', timeoutMs: 12000 })
  } catch (reason) {
    const status = (reason as { status?: number }).status
    if (status === 401 || status === 403) lock()
    throw reason
  }
}

/** lock 无参数，通知已挂载的学习页面撤销当前身份，无返回值，不删除密文或待交操作。 */
function lock() { window.dispatchEvent(new Event(lockEvent)) }

/** RangeEditor 接收一份已选书目和变更回调，返回本机文件、原文及行范围输入。解码失败保留当前内容，文件名和路径不随选择保存。 */
function RangeEditor({ row, update }: { row: Selection; update: (row: Selection) => void }) {
  const [error, report] = useState('')
  const reading = !!row.loading
  const text = excerpt(row)
  const label = row.item.value.title
  const alive = useRef(false)
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  /** replace 接收输入字符串，统一换行后重新选择全部行。超限、二进制文本提示错误，不改变已选范围。 */
  function replace(value: string) {
    if (encoder.encode(value).length > maxInput || value.includes('\u0000')) { update({ ...row, loading: false }); report('只接受不超过 512 KiB 的纯文本。已保留之前的输入。'); return }
    const lines = value.replace(/\r\n?/g,'\n').split('\n')
    report('')
    update({ ...row, loading: false, lines, from: 1, to: lines.length })
  }
  /** load 接收本机文件，异步严格解码。取消勾选或关闭窗口后丢弃迟到结果，避免重新添加已取消的资料。 */
  async function load(file?: File) {
    if (!file || reading) return
    // 在异步读取开始时立即使上一次预览失效，否则大文件尚在解码时仍可误存前一份原文。
    update({ ...row, loading: true })
    try {
      const value = await readTextFile(file)
      if (alive.current) replace(value)
    } catch {
      if (alive.current) {
        update({ ...row, loading: false })
        report('请选择不超过 512 KiB 的 UTF-8 TXT 或 Markdown 文件。已保留之前的输入。')
      }
    }
  }
  return <fieldset disabled={reading} className="mt-3 min-w-0 space-y-2">
    <input className="max-w-full" type="file" accept=".txt,.md,.markdown" aria-label={'选择文件 · ' + label}
      onChange={e => { void load(e.target.files?.[0]); e.target.value = '' }} />
    <textarea className="ui-textarea w-full" rows={3} aria-label={'资料正文 · ' + label} placeholder="粘贴有权离线保存的原文，或选择本机纯文本文件"
      value={row.lines.join('\n')} onChange={e => replace(e.target.value)} />
    <div className="flex flex-wrap items-center gap-2">
      <label>起始行 <input type="number" min={1} max={row.lines.length} className="ui-input w-24" aria-label={'起始行 · ' + label}
        value={row.from || ''} onChange={e => update({ ...row, from: Number(e.target.value) })} /></label>
      <label>结束行 <input type="number" min={row.from || 1} max={row.lines.length} className="ui-input w-24" aria-label={'结束行 · ' + label}
        value={row.to || ''} onChange={e => update({ ...row, to: Number(e.target.value) })} /></label>
      <span className="text-xs text-muted">原文 {row.lines.length} 行 · 选中 {encoder.encode(text).length} 字节</span>
    </div>
    {error && <Notice tone="error">{error}</Notice>}
    {text.trim() ? <details><summary className="cursor-pointer">核对选中的行</summary>
      <p className="max-h-40 overflow-auto whitespace-pre-wrap break-words">{text}</p></details> : <p>请填写正文并选择有效范围。</p>}
  </fieldset>
}

/** GoalReading 接收已解锁的设备身份、目标号、标题、在线准备许可、刷新序号和关闭回调，返回本目标的选段清单和批量下载窗口。
 * 目录变化保留本人输入，预览和确认两次检查原书目版本。空间不足、断网或另一页更新后保留表单和原副本。 */
export function GoalReading({ identity, goal, title, canPrepare, rev, close }: Props) {
  const [shelf, setShelf] = useState<Shelf>()
  const [retry, refresh] = useState(0)
  const [failure, fail] = useState('')
  const [rows, setRows] = useState<Selection[]>([])
  const [preview, setPreview] = useState<Preview>()
  const [limit, setLimit] = useState(2048)
  const [allowed, allow] = useState(false)
  const [busy, wait] = useState(false)
  const [message, saved] = useState('')
  const [error, report] = useState('')
  const alive = useRef(false)
  const enabled = useRef(canPrepare)
  enabled.current = canPrepare
  const library = useReading({ owner: identity, lock, items: shelf?.items, changed: () => refresh(n => n + 1) })
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  useEffect(() => {
    if (!canPrepare) return
    let stale = false
    catalog(identity.scope).then(data => {
      if (!stale) { setShelf(data); fail('') }
    }).catch(reason => { if (!stale) fail(errText(reason, '暂时无法读取目标书目，可继续阅读已有本机选段。')) })
    return () => { stale = true }
  }, [identity.scope, rev, retry, canPrepare])
  const targets = new Map(shelf?.targets.filter(target => target.goal === goal).map(t => [t.node || '',t.step || '整个目标']))
  const entries = shelf?.items.filter(item => item.status === 'active' && item.value.links.some(link => link.goal === goal && targets.has(link.node || ''))) ?? []
  const available = new Set(entries.map(item => item.material))
  // 别处移除了关联也不能清空未保存的输入。失效书目仅供本人取消勾选，服务端重读通过前不落盘。
  const visible = [...entries, ...rows.filter(row => !available.has(row.item.material)).map(row => row.item)]
  const local = new Map(library.files.map(file => [file.book.material,file]))
  const selected = new Map(rows.map(row => [row.item.material,row]))
  const outdated = rows.some(row => row.original?.cipher !== local.get(row.item.material)?.cipher ||
    !entries.some(item => item.material === row.item.material && item.heads.join() === row.item.heads.join()))
  const ready = canPrepare && rows.length > 0 && !outdated && rows.every(row => !row.loading && excerpt(row).trim())
  const used = library.files.reduce((sum,file) => sum + readingBytes(file),0)

  /** edit 接收资料和可选范围。省略范围表示取消，其他书目原输入保留。先前的预览和授权随任何内容变化失效，无返回值或写入。 */
  function edit(item: Item, row?: Selection) {
    setRows(current => {
      const index = current.findIndex(entry => entry.item.material === item.material)
      if (!row) return current.filter(entry => entry.item.material !== item.material)
      return index < 0 ? [...current,row] : current.map((entry,i) => i === index ? row : entry)
    })
    setPreview(undefined); allow(false); report(''); saved('')
  }
  /** finish 接收是否正式保存的布尔值，异步准备密文或核对版本后提交。过期响应不能更新已关闭的窗口，失败时撤销授权并保留输入。 */
  async function finish(commit: boolean) {
    if (busy || !ready || (commit && (!preview || !allowed))) return
    wait(true); report(''); allow(false)
    try {
      const latest = await catalog(identity.scope)
      if (!alive.current) return
      setShelf(latest); fail('')
      verifyMaterials(goal, latest, rows)
      if (!commit) {
        setPreview(await prepareReadings(identity, rows))
        return
      }
      await commitReadings(identity, preview!, limit, () => alive.current && enabled.current)
      saved('已保存 ' + rows.length + ' 份离线选段，可在下方打开阅读。')
      setRows([]); setPreview(undefined)
    } catch (reason) {
      setPreview(undefined)
      report(errText(reason, '未能保存本机选段，请重新核对。'))
    } finally { if (alive.current) { wait(false); library.refresh() } }
  }
  /** dismiss 无参数，关闭时核对尚未保存的输入。写入过程中阻止误关，取消不影响已有下载。 */
  function dismiss() {
    if (!busy && (!rows.some(row => row.lines.join('').length) || window.confirm('放弃本次尚未保存的资料选段？已有下载会保留。'))) close()
  }
  return <Dialog open wide mobileFullscreen title={canPrepare ? '按目标准备资料' : '阅读路线资料'} onClose={dismiss}>
    <div className="min-w-0 space-y-3 break-words text-sm">
      <strong>{title}{canPrepare && ' · ' + entries.length + ' 份关联资料'}</strong>
      {!canPrepare && <p>当前仅可阅读本机选段。请联网后在进行中的目标中准备资料。</p>}
      {canPrepare && <>
      <p className="text-xs text-muted">只保存在此浏览器。每份书目选一段，支持粘贴或选择 UTF-8 纯文本，每份最多 512 KiB。不会自动访问外链或上传正文。断网重开前请在今日学习开启离线启动。</p>
      {failure && <Notice tone="warn">{failure} <button className="underline" onClick={() => refresh(n => n+1)}>重读书目</button></Notice>}
      {!shelf && !failure && <p role="status">正在核对关联书目…</p>}
      {shelf && !entries.length && <p>请在学习资料中把书目关联到这个目标或其中的步骤。</p>}
      </>}
      <fieldset disabled={busy || !canPrepare} className="min-w-0 space-y-3">
        {visible.map(item => {
          const id = item.material
          const row = selected.get(id)
          const file = local.get(id)
          const pending = file?.book.pending.length ?? 0
          const shared = item.value.links.some(link => link.goal !== goal)
          const steps = item.value.links.filter(link => link.goal === goal).map(link => targets.get(link.node || '')).filter(Boolean)
          return <article key={id} className="min-w-0 rounded-lg border border-hairline p-3">
            <label className="flex items-start gap-2"><input type="checkbox" className="mt-1" aria-label={'选择资料 · ' + item.value.title}
              checked={!!row} disabled={!row && (!!pending || !available.has(id))}
              onChange={e => edit(item,e.target.checked ? { item, original:file, lines:[''],from:1,to:1 } : undefined)} />
              <span>{item.value.title} · {formats[item.value.source.format]} · {steps.join('、')}</span></label>
            <p className="mt-1 text-xs text-muted">{locationOf(item.value.source)} · {file?.book.range ?
              (!file.book.suspended && sameEdition(file.book,item) ? '本机已有选段' : '旧版已暂停') : '本机未下载'}
              {shared && ' · 多个目标共用一份，替换后同时生效'}</p>
            {!!pending && <p>有 {pending} 条阅读位置待交，请先处理后再替换。</p>}
            {row && <RangeEditor row={row} update={value => edit(item,value)} />}
          </article>
        })}
        {outdated && <Notice tone="warn">资料版本、目标关联或本机选段有变化。请先保留需要的输入，取消对应勾选后重新核对。</Notice>}
        {!!visible.length && <div className="flex flex-wrap items-center gap-2">
          <label>资料总上限 <select className="ui-select" aria-label="目标资料总上限" value={limit} onChange={e => { setLimit(Number(e.target.value)); allow(false) }}>
            {[128,512,1024,2048,4096].map(n => <option key={n} value={n}>{n} KiB</option>)}
          </select></label>
          <span className="text-muted">本工作区已用约 {Math.ceil(used/1024)} KiB</span>
          <button className="ui-btn" disabled={!ready} onClick={() => void finish(false)}>预览下载 · {rows.length} 份</button>
        </div>}
        {preview && !outdated && <div className="space-y-2 rounded-lg border border-hairline p-3">
          <p>共 {preview.count} 份 · 替换已有选段 {rows.filter(row => row.original?.book.range).length} 份 · 保存后总占用约 {Math.ceil(preview.total/1024)} KiB</p>
          {preview.total > limit * 1024 && <Notice tone="warn">超过资料总上限，请缩小范围或调高上限。</Notice>}
          <label className="flex items-start gap-2"><input aria-label="授权本机保存所选资料" type="checkbox" checked={allowed} onChange={e => allow(e.target.checked)} />
            我有权在本机保存这些文字，已核对版本和替换范围。只保存所选行，手动提交的阅读位置随资料同步。</label>
          <button className="ui-btn ui-btn-primary" disabled={!allowed || preview.total > limit * 1024} onClick={() => void finish(true)}>加密保存所选资料</button>
        </div>}
        {error && <Notice tone="error">{error}</Notice>}
        {message && <p role="status">{message}</p>}
      </fieldset>
      <ReadingPanel library={library} items={shelf?.items} goal={goal} showEmpty={!canPrepare} />
      <button className="ui-btn" disabled={busy} onClick={dismiss}>关闭资料准备</button>
    </div>
  </Dialog>
}
