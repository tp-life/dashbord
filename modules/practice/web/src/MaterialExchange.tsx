// 书目交换的临时状态只存在本次对话框。外部文本仅按纯文本渲染，不加载附件或链接，保存和撤销均须明确点击。
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { errText } from './shared'
import { formats, locationOf, type Item, type Source } from './materials'

type Mode = 'export' | 'import' | 'history'
type Format = 'json' | 'csv' | 'md' | 'xlsx'
type Mapping = Record<string, number>
type Candidate = { id: string; title: string; subject: string; edition: string; extra?: string[]; fill?: string }
type Row = { item: { title: string; subject: string; tags: string[]; source: Source }; status: keyof typeof statuses; matches?: Candidate[]; reason?: string }
type Preview = { digest: string; rows: Row[] }
// 临时筛选只保存保护点和操作号，不将原文、映射或导入授权带回资料库。
export type BatchScope = { id: string; operations: string[] }
type Batch = BatchScope & { titles: string[]; created: number; merged: number; undone?: boolean; reason?: string }
type Response = { operations?: string[]; preview?: Preview; headers?: string[]; mapping?: Mapping; document?: string; display?: string; batches?: Batch[]; incomplete?: boolean; id?: string; replayed?: boolean }
type Props = { showBatch: (scope: BatchScope) => void; mode: Mode; selection: Item[]; outdated: boolean; rev: number; close: () => void; reload: () => void }
const titles = { export: '导出所选资料', import: '导入资料包', history: '资料导入记录' }
const statuses = { new: '新增', duplicate: '相同书目', conflict: '可能冲突', seen: '重复项', invalid: '无法映射' }
const columns = { title: '名称', subject: '学科', format: '类型编号', tags: '标签', origin: '来源', url: '公开链接', edition: '版本', anchor: '章节或位置', page: '页码', start_ms: '开始毫秒', end_ms: '结束毫秒', path: '仓库相对路径', symbol: '符号', line: '起始行', last_line: '末行' }
const markdownSample = '| title | subject | format | tags | edition | page |\n| --- | --- | --- | --- | --- | --- |\n| 并发入门 | Go | book | 并发,通道 | 第二版 | 13 |\n'
const sample = 'title,subject,format,tags,edition,page\n并发入门,Go,book,"并发,通道",第二版,13\n'

/** exchange 接收面板动作和所选数据，异步返回书目交换结果。网络或版本错误由对话框保留原输入并显示。 */
function exchange(data: object) {
  return api<Response>('/api/practice/materials/exchange', { method: 'POST', body: JSON.stringify(data) })
}

/** download 接收已核对的文本与格式，触发本机下载并延迟释放临时地址。浏览器不支持下载时由调用者提示复制文本。 */
function download(text: string, format: Format) {
  const type = { json: 'application/json', csv: 'text/csv', md: 'text/markdown', xlsx: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet' }[format]
  const file = format === 'xlsx' ? new Blob([Uint8Array.from(atob(text), c => c.charCodeAt(0))], { type }) : new Blob([text], { type: type + ';charset=utf-8' })
  const url = URL.createObjectURL(file)
  const link = document.createElement('a')
  link.href = url
  link.download = 'practice-materials.' + format
  try { link.click() } finally { window.setTimeout(() => URL.revokeObjectURL(url), 30000) }
}

/** ImportRows 接收预检结果、行选择和更改回调，返回逐条差异表。重复和非法内容只能跳过，不能提交无效合并。 */
function ImportRows({ preview, picks, change }: { preview: Preview; picks: string[]; change: (values: string[]) => void }) {
  return <div className="space-y-3">
    <p className="font-medium">{Object.entries(statuses).map(([key,label]) => label + ' ' + preview.rows.filter(r => r.status === key).length).join(' · ')}</p>
    <p className="text-xs text-muted">同名、相同文档链接、仓库定位或引用都需要核对。合并只补充下方列出的学科与标签，原有标题、定位和个人进度保持不变。链接未联网验证。</p>
    <div className="max-h-[44vh] space-y-2 overflow-y-auto">
      {preview.rows.map(({ item, status, matches, reason }, i) => <div key={i} className="min-w-0 space-y-1 rounded-lg bg-canvas p-3">
        <strong>{i + 1}. {item.title || '未映射名称'} · {statuses[status]}</strong>
        <p>{[item.subject, Object.hasOwn(formats,item.source.format) ? formats[item.source.format] : item.source.format, ...item.tags.map(t => '#' + t)].filter(Boolean).join(' · ')}</p>
        <p className="text-xs text-muted">{[locationOf(item.source), item.source.url].filter(Boolean).join(' · ')}</p>
        {reason && <p className="text-xs">{reason}</p>}
        {matches?.map(m => <p className="text-xs text-muted" key={m.id}>已有 {m.title} · {[m.subject, m.edition, m.id.slice(0,8)].filter(Boolean).join(' · ')}</p>)}
        {status !== 'seen' && status !== 'invalid' && <select className="ui-select w-full" aria-label={'第 ' + (i + 1) + ' 项导入方式'} value={picks[i] ?? 'skip'}
          onChange={e => change(picks.map((p,n) => n === i ? e.target.value : p))}>
          <option value="skip">跳过</option><option value="copy">{status === 'new' ? '新增资料' : '保留两份独立资料'}</option>
          {matches?.filter(m => m.fill || m.extra?.length).map(m => <option value={m.id} key={m.id}>合并至 {m.title} · {m.id.slice(0,8)}</option>)}
        </select>}
        {matches?.filter(m => m.id === picks[i]).map(m => <p key={m.id}>将补入 {[m.fill && '学科「' + m.fill + '」', ...(m.extra ?? []).map(t => '#' + t)].filter(Boolean).join('、')}</p>)}
      </div>)}
    </div>
    <div className="flex flex-wrap gap-2">
      <button className="ui-btn ui-btn-sm" onClick={() => change(preview.rows.map(r => r.status === 'new' ? 'copy' : 'skip'))}>只选新增</button>
      <button className="ui-btn ui-btn-sm" onClick={() => change(preview.rows.map(() => 'skip'))}>全部跳过</button>
    </div>
  </div>
}

/** MaterialExchange 接收模式、所选资料及版本状态、刷新序号和关闭、重载回调，返回交换对话框。任何失败都保留本次输入，重试仍由用户发起。 */
export function MaterialExchange({ showBatch, mode, selection, outdated, rev, close, reload }: Props) {
  const [format, setFormat] = useState<Format>('json')
  const [positions, setPositions] = useState<string[]>([])
  const [text, setText] = useState('')
  const [display, setDisplay] = useState('')
  const [headers, setHeaders] = useState<string[]>()
  const [mapping, setMapping] = useState<Mapping>()
  const [preview, setPreview] = useState<Preview>()
  const [picks, setPicks] = useState<string[]>([])
  const [history, setHistory] = useState<Response>()
  const [undo, setUndo] = useState('')
  const [error, setError] = useState('')
  const [success, setSuccess] = useState('')
  const [busy, setBusy] = useState(false)
  const [receipt, setReceipt] = useState<BatchScope>()
  const [retry, setRetry] = useState(0)
  const lock = useRef(false)
  const oversized = mode === 'import' && format !== 'xlsx' && new TextEncoder().encode(text).length > 1048576
  const choices = picks.flatMap((value, index) => value === 'skip' ? [] : [{ index, target: value === 'copy' ? '' : value }])
  // 同步到达后必须重新核对撤销范围，特别是另一端已修改过合并后的标签时，不能继续使用旧选择。
  useEffect(() => {
    if (mode !== 'history') return
    let stale = false
    setUndo('')
    exchange({ action: 'history' }).then(result => {
      if (!stale) setHistory(result)
    }).catch(e => {
      if (!stale) { setHistory(undefined); setError(errText(e, '读取导入记录失败')) }
    })
    return () => { stale = true }
  }, [mode, rev, retry])

  /** reset 接收替换的原文和格式，废弃预检与映射，无返回值及外部错误。手动变更文件不能继续使用旧摘要。 */
  function reset(value: string, kind: Format) {
    setReceipt(undefined)
    setText(value); setDisplay(''); setFormat(kind); setHeaders(undefined); setMapping(undefined); setPreview(undefined); setPicks([]); setSuccess(''); setError('')
  }
  /** run 接收异步操作，无业务返回值。提交期间禁用所有可改变范围的控件，失败只解锁且不自动重发。 */
  async function run(action: () => Promise<void>) {
    if (lock.current) return
    lock.current = true
    setBusy(true); setError(''); setSuccess('')
    try { await action() }
    catch (e) { setError(errText(e, '操作未完成，请核对后重试')) }
    finally { lock.current = false; setBusy(false) }
  }
  /** read 接收浏览器选中的文件，异步读取文件，先废弃旧预览，失败时不能误提交上一份。文件路径和文件名都不会传给工作台。 */
  async function read(file: File) {
    reset('', format)
    if (file.size > 1048576 || !/\.(json|csv|md|markdown|xlsx)$/i.test(file.name)) throw new Error('请选择 1 MiB 以内的 JSON、CSV、Markdown 或 XLSX 文件')
    const kind = file.name.toLowerCase().split('.').at(-1)
    const bytes = new Uint8Array(await file.arrayBuffer())
    if (kind === 'xlsx') {
      // 仅工作簿需要二进制传输。分段构建字符串以避免大文件展开参数超过手机浏览器调用栈。
      let binary = ''
      for (let i = 0; i < bytes.length; i += 8192) binary += String.fromCharCode(...bytes.subarray(i, i + 8192))
      reset(btoa(binary), 'xlsx')
      setDisplay('已选择工作簿 · ' + file.size + ' 字节')
      return
    }
    let content: string
    try { content = new TextDecoder('utf-8', { fatal: true }).decode(bytes) }
    catch { throw new Error('请将文本另存为 UTF-8 后重试') }
    if (content.includes('\0')) throw new Error('只支持 UTF-8 纯文本')
    reset(content, kind === 'markdown' ? 'md' : kind as Format)
  }
  /** submit 接收预览、导出、提交或撤销动作，异步核对并更新页面。预览只生成待选项，网络错误不清空输入。 */
  async function submit(action: 'preview' | 'export' | 'import' | 'undo') {
    // 重新预检时旧选择即失效。提交遇到网络错误仍保留原文及选择，以便查询已写入的回执。
    if (action === 'preview') { setPreview(undefined); setPicks([]) }
    if (action === 'export') {
      const scope = selection.map(s => ({ material: s.material, heads: s.heads, position: positions.includes(s.material) }))
      const result = await exchange({ action, format, scope })
      setText(result.document ?? ''); setDisplay(result.display ?? '')
      return
    }
    const result = await exchange(action === 'undo' ? { action, batch: undo, confirm: true } :
      { action, format, document: text, mapping, choices: action === 'import' ? choices : undefined, digest: preview?.digest, confirm: action === 'import' })
    if (action === 'preview') {
      setHeaders(result.headers); setMapping(result.mapping ?? (result.headers ? {} : undefined)); setPreview(result.preview)
      setPicks(result.preview?.rows.map(r => r.status === 'new' ? 'copy' : 'skip') ?? [])
      return
    }
    reset('', format)
    if (action === 'import' && result.id && result.operations) setReceipt({ id: result.id, operations: result.operations })
    setSuccess((result.replayed ? '该操作已处理，未重复写入' : action === 'undo' ? '已撤销导入' : '资料导入成功') + ' · ' + result.id?.slice(0,8))
    setRetry(n => n + 1); reload()
  }
  return <Dialog open mobileFullscreen wide title={titles[mode]} onClose={() => { if (!lock.current) close() }}>
    <fieldset disabled={busy} className="min-w-0 space-y-3 break-words text-sm">
      {mode !== 'history' && <>
        <label>交换格式 <select className="ui-select" aria-label="资料交换格式" value={format} onChange={e => reset(mode === 'export' || format === 'xlsx' || e.target.value === 'xlsx' ? '' : text, e.target.value as Format)}>
          <option value="json">JSON 资料包</option><option value="csv">CSV 表格</option><option value="md">Markdown 表格</option><option value="xlsx">Excel 工作簿</option>
        </select></label>
        <p className="text-xs text-muted">仅交换书目，最多 200 份、1 MiB。不含原件、权限、续学位置、历史、目标关联、卡片和拆解任务。{format !== 'json' ? '表格无包校验值，公式型文本加单引号保护。' : '使用 practice.materials.v1，不支持附件。'}</p>
      </>}
      {mode === 'export' && <>
        <p>默认包含书名、学科、类型、标签和稳定引用号。请核对其中是否含私人信息。逐份勾选后才会导出该项全部定位，包括链接、版本、路径和时间。私有阅读标记和已绑定的仓库定位始终排除。</p>
        <div className="max-h-52 space-y-2 overflow-auto">
          {selection.map(s => <div key={s.material} className="rounded-lg bg-canvas p-2">
            <strong>{s.value.title}</strong> · {[s.value.subject,formats[s.value.source.format],...s.value.tags].filter(Boolean).join(' · ')}
            {(locationOf(s.value.source) || s.value.source.url) && <label className="flex min-h-9 items-center gap-2">
              <input type="checkbox" aria-label={'分享定位 ' + s.value.title} checked={positions.includes(s.material)} onChange={e => {
                setText(''); setDisplay(''); setPositions(e.target.checked ? [...positions,s.material] : positions.filter(key => key !== s.material))
              }} />
              允许分享定位 · {[locationOf(s.value.source),s.value.source.url].filter(Boolean).join(' · ')}
            </label>}
          </div>)}
        </div>
        {outdated && <Notice tone="warn">资料版本已变化，请关闭后重新选择。</Notice>}
        <button className="ui-btn" disabled={outdated} onClick={() => run(() => submit('export'))}>生成导出预览</button>
        {text && !outdated && <div className="space-y-2">
          <textarea aria-label="资料导出内容" readOnly rows={7} className="ui-input h-auto w-full font-mono text-xs" value={format === 'xlsx' ? display : text} />
          <button className="ui-btn ui-btn-primary" onClick={() => { try { download(text,format) } catch { setError('下载失败，请复制预览内容保存') } }}>下载资料{format === 'json' ? '包' : '表格'}</button>
        </div>}
      </>}
      {mode === 'import' && <>
        <p>选择工作簿、UTF-8 文件或粘贴文本。预检和确认会将完整文件发送到当前工作台，包含未映射列。请先移除无权使用的内容。</p>
        <input className="w-full" type="file" aria-label="选择资料包" accept=".json,.csv,.markdown,.md,.xlsx" onChange={e => {
          const file = e.target.files?.[0]
          e.target.value = ''
          if (file) void run(() => read(file))
        }} />
        {format === 'xlsx' ? <p>只接受一张连续的可见纯值工作表。请先去除公式、合并单元格、隐藏内容、宏、附件与链接对象。{display}</p> :
        <textarea className="ui-input h-auto w-full font-mono text-xs" rows={preview ? 3 : 7} aria-label="资料包文本" value={text} onChange={e => reset(e.target.value, format)} />}
        {format !== 'json' && <details className="space-y-2" open={headers && mapping?.title === undefined ? true : undefined}>
          <summary className="cursor-pointer text-primary">表格列映射与样例</summary>
          <p>Markdown 仅支持一张表格，第二行用 --- 分隔。第一行为表头，名称必填，未选择的列不会保存。类型使用编号，如 book、pdf、video。标签用逗号分隔，时间使用毫秒。</p>
          <a className="underline" download="materials-example.csv" href={'data:text/csv;charset=utf-8,' + encodeURIComponent('\ufeff' + sample)}>下载 CSV 示例</a>
          {format === 'md' && <a className="ml-3 underline" download="materials-example.md" href={'data:text/markdown;charset=utf-8,' + encodeURIComponent(markdownSample)}>下载 Markdown 示例</a>}
          {format === 'xlsx' && <button className="ml-3 underline" onClick={() => run(async () => {
            const result = await exchange({ action: 'example', format: 'xlsx' })
            if (!result.document) throw new Error('未能生成示例表格')
            download(result.document, 'xlsx')
          })}>下载 XLSX 示例</button>}
          <pre className="overflow-auto whitespace-pre-wrap break-words text-xs">{format === 'md' ? markdownSample : sample}</pre>
          {headers && <div className="grid gap-2 sm:grid-cols-2">
            {Object.entries(columns).map(([key,name]) => <label className="min-w-0" key={key}>{name}
              <select className="ui-select w-full" aria-label={'映射' + name} value={mapping?.[key] ?? ''} onChange={e => {
                const next = { ...mapping }
                if (e.target.value === '') delete next[key]
                else next[key] = Number(e.target.value)
                setMapping(next); setPreview(undefined); setPicks([]); setError('')
              }}>
                <option value="">忽略</option>
                {headers.map((h,i) => <option key={i} value={i}>{i + 1} · {h}</option>)}
              </select>
            </label>)}
          </div>}
        </details>}
        {headers && <p className="text-xs text-muted">未映射列 · {headers.filter((h,i) => !Object.values(mapping ?? {}).includes(i) && !(i === 0 && h === 'practice.materials.csv.v1')).join('、') || '无'}</p>}
        {oversized && <Notice tone="warn">文本超过 1 MiB，请分批导入。</Notice>}
        <button className="ui-btn" disabled={!text.trim() || oversized} onClick={() => run(() => submit('preview'))}>预检资料包</button>
        {preview && <>
          <ImportRows preview={preview} picks={picks} change={setPicks} />
          <p>将写入 {choices.length} 项。确认前创建保护点，任何一项写入失败都会整批回滚。</p>
          <button className="ui-btn ui-btn-primary" disabled={!choices.length} onClick={() => run(() => submit('import'))}>确认导入资料</button>
        </>}
      </>}
      {mode === 'history' && <>
        <button className="ui-btn ui-btn-sm" onClick={() => { setError(''); setRetry(n => n + 1) }}>刷新导入记录</button>
        {history?.incomplete && <Notice tone="warn">部分保护点或修订还未同步完整，请同步后刷新。</Notice>}
        {history && !history.batches?.length && <p>暂无资料导入记录。</p>}
        {history?.batches?.map(b => <section key={b.id} className="space-y-2 rounded-lg bg-canvas p-3">
          <strong>批次 {b.id.slice(0,8)} · 新增 {b.created} 份 · 合并 {b.merged} 份</strong>
          <p className="max-h-36 overflow-auto text-xs">{b.titles.join('、')}</p>
          {!!b.operations?.length && <button className="ui-btn ui-btn-sm mr-2" onClick={() => showBatch({ id: b.id, operations: b.operations })}>查看这批资料</button>}
          {b.undone ? <p>已撤销导入</p> : b.reason ? <Notice tone="warn">{b.reason}</Notice> : undo !== b.id ?
            <button className="ui-btn ui-btn-sm" onClick={() => setUndo(b.id)}>撤销这批资料</button> : <>
              <p>新建资料将移至「已移除」，合并过的资料恢复导入前的标签和学科。后续改动会阻止整批撤销。</p>
              <div className="flex flex-wrap gap-2">
                <button className="ui-btn" onClick={() => run(() => submit('undo'))}>确认撤销导入</button>
                <button className="ui-btn" onClick={() => setUndo('')}>保留这批资料</button>
              </div>
            </>}
        </section>)}
      </>}
      {error && <Notice tone="error">{error}</Notice>}
      {success && <p role="status" className="font-medium text-primary">{success}</p>}
      {receipt && <button className="ui-btn ui-btn-primary" onClick={() => showBatch(receipt)}>查看本次导入</button>}
      <div className="flex justify-end"><button className="ui-btn" onClick={close}>返回资料库</button></div>
    </fieldset>
  </Dialog>
}
