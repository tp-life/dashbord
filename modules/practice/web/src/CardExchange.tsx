// 卡片交换对话框。默认仅在本次打开期间保留原文件和预览，只有主动排队才加密暂存输入。外部字段仅渲染为文字。
import { PreviewTasks } from './PreviewQueue'
import { useEffect, useRef, useState } from 'react'
import type { PracticeCard, PracticeDeck } from './api'
import { api, Dialog, Notice } from './runtime'
import { CARD_KIND_LABEL, errText } from './shared'

export type CardFile = 'tsv' | 'apkg' | 'markdown'
type Columns = { front: number; back: number; tags: number }
type Entry = Pick<PracticeCard, 'front' | 'back' | 'tags' | 'kind'>
type Match = { id: string; back: string; extra?: string[] }
type Row = Entry & {
  key: string
  status: keyof typeof statuses
  deck?: string
  model?: string
  fields?: string[]
  media?: boolean
  scheduled?: boolean
  siblings?: number
  issue?: string
  matches?: Match[]
}
type Batch = { id: string; ids: string[]; created: number; merged: number; reason?: string; undone?: boolean }
type Result = CardPreview
export type CardPreview = {
  id?: string
  replayed?: boolean
  ids?: string[]
  preview?: { digest: string; rows: Row[] }
  history?: Batch[]
  media?: number
  mapping?: Columns
  document?: string
  items?: Entry[]
}
export type CardTransfer = { mode: 'import' | 'history' | 'export'; format: CardFile; ids?: string[] }
type Props = {
  initial: CardTransfer
  deck: string
  decks: PracticeDeck[]
  rev: number
  close: () => void
  refresh: () => void
  locate: (ids: string[]) => void
}
const statuses = { new: '新增', duplicate: '相同问答', conflict: '同题待核对', seen: '已导入或重复', invalid: '无法映射' }
const formats = { tsv: 'Anki TSV', apkg: 'Anki 卡包 (.apkg)', markdown: 'Markdown' }
const labels = { front: '正面', back: '背面', tags: '标签' }
const example =
  '#separator:tab\n#html:true\n#tags column:3\nGo 的通道如何关闭？\t使用 close(ch)\t并发 Go\n{{c1::互斥锁}} 保护临界区\t同一时刻只允许一个持有者\t并发'

/** request 接收本次交换动作、显式范围及可选的预检工作区 scope，异步返回服务器核对结果。网络异常由调用者展示并保留输入。 */
function request(data: object, scope?: string) {
  return api<Result>('/api/practice/cards/exchange', { method: 'POST', headers:scope ? { 'X-Practice-Scope':scope } : {}, timeoutMs: 30000, body: JSON.stringify(data) })
}

/** saveFile 接收已核对文本及文件格式，触发浏览器下载，无返回值。解码或下载异常由对话框提示重试。 */
function saveFile(doc: string, format: CardFile) {
  const blob =
    format === 'apkg'
      ? new Blob([Uint8Array.from(atob(doc), (c) => c.charCodeAt(0))], { type: 'application/zip' })
      : new Blob([doc], { type: format === 'tsv' ? 'text/tab-separated-values;charset=utf-8' : 'text/markdown;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const anchor = document.createElement('a')
  anchor.download = 'practice-cards.' + (format === 'markdown' ? 'md' : format)
  anchor.href = url
  try {
    anchor.click()
  } finally {
    window.setTimeout(() => URL.revokeObjectURL(url), 30000)
  }
}

/** CardRows 接收预检行、每行选择与更新函数，返回差异列表。只将用户明确选中的同问同答卡作为追加标签目标。 */
function CardRows({ rows, picks, choose }: { rows: Row[]; picks: string[]; choose: (next: string[]) => void }) {
  const [filter, setFilter] = useState('')
  return (
    <div className="space-y-3 text-sm">
      <div className="flex flex-wrap gap-2">
        <button className="ui-btn ui-btn-sm" aria-pressed={!filter} onClick={() => setFilter('')}>
          全部 {rows.length}
        </button>
        {Object.entries(statuses).map(([key, label]) => (
          <button
            className="ui-btn ui-btn-sm"
            aria-pressed={key === filter}
            key={key}
            onClick={() => setFilter(filter === key ? '' : key)}
          >
            {label} {rows.filter((row) => row.status === key).length}
          </button>
        ))}
      </div>
      <p className="text-xs text-muted">
        挖空 {rows.filter((r) => r.kind === 'cloze').length} · 含媒体 {rows.filter((r) => r.media).length} · 含排期或暂停状态{' '}
        {rows.filter((r) => r.scheduled).length}
      </p>
      <div className="max-h-[42vh] space-y-2 overflow-auto">
        {rows.map((row, index) =>
          filter && filter !== row.status ? null : (
            <article key={index} className="min-w-0 space-y-1 rounded-xl bg-canvas p-3">
              <p className="text-xs text-muted">
                第 {index + 1} 条 · {statuses[row.status]} ·{' '}
                {[CARD_KIND_LABEL[row.kind], row.deck, row.model].filter(Boolean).join(' · ')}
              </p>
              <strong className="block whitespace-pre-wrap">{row.front || '正面为空'}</strong>
              <p className="whitespace-pre-wrap">{row.back || '无背面补充'}</p>
              {!!row.tags?.length && <p className="text-xs text-muted">{row.tags.map((t) => '#' + t).join(' ')}</p>}
              {row.fields && <p className="text-xs text-muted">原字段 · {row.fields.join(' / ')}</p>}
              {row.issue && <p className="text-tone-error">{row.issue}</p>}
              {row.media && <p>引用媒体已跳过，请核对题意是否完整。</p>}
              {(row.siblings ?? 0) > 1 && (
                <p>
                  原有 {row.siblings} 个卡面，按一条笔记导入。{row.kind === 'cloze' ? '保留挖空序号。' : '不生成反向卡。'}
                </p>
              )}
              {row.matches?.map((m) => (
                <p key={m.id} className="text-xs text-muted">
                  现有卡 {m.id.slice(-8)} · {m.back || '无背面补充'}
                </p>
              ))}
              {!['seen', 'invalid'].includes(row.status) && (
                <select
                  className="ui-select w-full"
                  aria-label={'第 ' + (index + 1) + ' 条卡片处理方式'}
                  value={picks[index] || 'skip'}
                  onChange={(e) => choose(picks.map((p, i) => (i === index ? e.target.value : p)))}
                >
                  <option value="skip">跳过</option>
                  <option value="copy">{row.status === 'new' ? '新建卡片' : '保留独立副本'}</option>
                  {row.matches
                    ?.filter((m) => m.extra?.length)
                    .map((m) => (
                      <option key={m.id} value={m.id}>
                        给 {m.id.slice(-8)} 补标签 · {m.extra?.join('、')}
                      </option>
                    ))}
                </select>
              )}
            </article>
          ),
        )}
      </div>
      <div className="flex gap-2">
        <button
          className="ui-btn ui-btn-sm"
          onClick={() => choose(rows.map((r) => (r.status === 'new' && !r.media ? 'copy' : 'skip')))}
        >
          只选无媒体新增项
        </button>
        <button className="ui-btn ui-btn-sm" onClick={() => choose(rows.map(() => 'skip'))}>
          全部跳过
        </button>
      </div>
    </div>
  )
}

/** CardExchange 接收操作、目标牌组、刷新序号与导航回调，返回卡片交换对话框。上传失败不会保留过期的预览或重试写操作。 */
export function CardExchange({ initial, deck, decks, rev, close, refresh, locate }: Props) {
  const [mode, setMode] = useState(initial.mode)
  const [format, setFormat] = useState(initial.format)
  const [target, setTarget] = useState(deck || 'default')
  const [text, setText] = useState('')
  const [sourceScope, bind] = useState<string>()
  const [fileInfo, setFileInfo] = useState('')
  const [mapping, setMapping] = useState<Columns>()
  const [fields, setFields] = useState<string[]>([])
  const [result, setResult] = useState<Result>()
  const [history, setHistory] = useState<Batch[]>()
  const [picks, setPicks] = useState<string[]>([])
  const [undo, setUndo] = useState('')
  const [retry, setRetry] = useState(0)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const lock = useRef(false)
  const chosen = picks.flatMap((p, index) => (p === 'skip' ? [] : [{ index, target: p === 'copy' ? '' : p }]))
  const tooLong = format !== 'apkg' && new TextEncoder().encode(text).length > 2097152
  // 收到其他窗口的变更后重新读取撤销资格。较老的返回不得覆盖当前记录或沿用确认按钮。
  useEffect(() => {
    if (mode !== 'history') return
    let stale = false
    setUndo('')
    request({ action: 'history' })
      .then((r) => {
        if (!stale) setHistory(r.history ?? [])
      })
      .catch((e) => {
        if (!stale) {
          setHistory(undefined)
          setError(errText(e, '读取导入记录失败'))
        }
      })
    return () => {
      stale = true
    }
  }, [mode, rev, retry])

  /** reset 接收新文本 value 与可选来源工作区 scope，废弃旧的查重和选择结果，无返回值与外部错误。
   * 修改接续的卡片文本仍属于同一份私有输入，只有明确换文件或清空后才能释放原工作区约束。
   */
  function reset(value = '', scope?: string) {
    bind(value ? scope : undefined)
    setText(value)
    setFileInfo('')
    setMapping(undefined)
    setFields([])
    setResult(undefined)
    setPicks([])
    setError('')
  }
  /** run 接收一次异步操作，在处理期间锁住全部输入，返回完成任务。失败保留用户选项，禁止自动重复提交。 */
  async function run(action: () => Promise<void>) {
    if (lock.current) return
    lock.current = true
    setBusy(true)
    setError('')
    try {
      await action()
    } catch (e) {
      setError(errText(e, '操作未完成，请核对后重试'))
    } finally {
      lock.current = false
      setBusy(false)
    }
  }
  /** read 接收本机文件，异步读取为文本或卡包字节，失败时提示格式错误。只传文件内容，不传文件名与路径。 */
  async function read(file: File) {
    reset()
    const ext = file.name.toLowerCase().split('.').at(-1)
    if (!ext || !['apkg', 'md', 'markdown', 'tsv', 'txt'].includes(ext)) throw new Error('请提供 .apkg、.tsv、.txt 或 .md 文件')
    if (file.size > (ext === 'apkg' ? 16 : 2) * 1048576) throw new Error('文件过大，请按牌组分批导出并取消媒体')
    const bytes = new Uint8Array(await file.arrayBuffer())
    if (ext === 'apkg') {
      // 手机浏览器不能把大数组一次展开为函数参数，分片生成传输字节串。
      let binary = ''
      for (let i = 0; i < bytes.length; i += 8192) binary += String.fromCharCode(...bytes.subarray(i, i + 8192))
      setFormat('apkg')
      setText(btoa(binary))
      setFileInfo('已选择 Anki 卡包 · ' + file.size + ' 字节')
    } else {
      setFormat(ext === 'md' || ext === 'markdown' ? 'markdown' : 'tsv')
      try {
        setText(new TextDecoder('utf-8', { fatal: true }).decode(bytes))
      } catch {
        throw new Error('请另存为 UTF-8 后重试')
      }
    }
  }

  /** inspect 无参数，按当前牌组、文本、列号或所选卡片请求只读预览。异步错误交给 run，未确认前不写入。 */
  async function inspect() {
    const r = await request(
      mode === 'export'
        ? { action: 'export', format, ids: initial.ids }
        : { action: 'preview', format, deck_id: target, text, mapping },
      sourceScope,
    )
    display(r)
  }

  /** display 接收刚复核的卡包响应 r，设置字段映射和默认选择，无返回值。每次预检都重建选择，不能继承上一文件的导入决定。 */
  function display(r: Result) {
    setResult(r)
    const rows = r.preview?.rows || []
    setFields(rows.reduce<string[]>((all, row) => ((row.fields?.length ?? 0) > all.length ? row.fields! : all), []))
    setPicks(rows.map((row) => (row.status === 'new' && !row.media ? 'copy' : 'skip')))
  }

  /** commit 无参数，异步提交当前预检中选定的行。服务端发现冲突时保留输入，等待重新预检。 */
  async function commit() {
    const r = await request({
      action: 'import',
      format,
      text,
      mapping,
      deck_id: target,
      picks: chosen,
      confirm: true,
      digest: result?.preview?.digest,
    }, sourceScope)
    reset()
    setResult(r)
    refresh()
  }

  /** withdraw 接收已二次确认的批次号，异步执行整批撤销并刷新。并发变更导致的拒绝由 run 提示。 */
  async function withdraw(batch: string) {
    await request({ action: 'undo', batch, confirm: true })
    setUndo('')
    setHistory(undefined)
    setRetry((x) => x + 1)
    refresh()
  }

  const cols = mapping || result?.mapping || { front: 1, back: 2, tags: 0 }
  const title = { import: '导入知识卡片', export: '导出知识卡片', history: '卡片导入记录' }[mode]
  return (
    <Dialog
      open
      wide
      mobileFullscreen
      title={title}
      onClose={() => {
        if (!lock.current) close()
      }}
    >
      <fieldset disabled={busy} className="min-w-0 space-y-3 text-sm [overflow-wrap:anywhere]">
        {mode !== 'history' && !result?.id && (
          <div className="flex flex-wrap gap-3">
            <label className="min-w-0 grow">
              文件格式
              <select
                className="ui-select block w-full"
                value={format}
                onChange={(e) => {
                  reset()
                  setFormat(e.target.value as CardFile)
                }}
              >
                {Object.entries(formats).map(([k, v]) => (
                  <option key={k} value={k}>
                    {v}
                  </option>
                ))}
              </select>
            </label>
            {mode === 'import' && (
              <label className="min-w-0 grow">
                导入到牌组
                <select
                  className="ui-select block w-full"
                  value={target}
                  onChange={(e) => {
                    setTarget(e.target.value)
                    setResult(undefined)
                    setPicks([])
                  }}
                >
                  {!decks.some((d) => d.id === target) && (
                    <option value={target} disabled>
                      等待核对牌组
                    </option>
                  )}
                  {decks.map((d) => (
                    <option key={d.id} value={d.id}>
                      {d.name}
                      {d.suspended ? '（已暂停）' : ''}
                    </option>
                  ))}
                </select>
              </label>
            )}
          </div>
        )}
        {mode === 'import' && !result?.id && (
          <>
            <p className="text-xs text-muted">
              最多 500 条。文本限 2 MiB，卡包限 16
              MiB。按笔记提取文字和标签，忽略模板、媒体、排期和学习记录。新卡以学习中状态加入所选牌组。预检和确认会把整个文件发送到当前工作台，请先移除敏感内容。
            </p>
            <input
              type="file"
              className="block w-full"
              aria-label="选择卡片文件"
              accept=".tsv,.txt,.md,.markdown,.apkg"
              onChange={(e) => {
                const file = e.target.files?.[0]
                e.target.value = ''
                if (file) void run(() => read(file))
              }}
            />
            {format === 'apkg' ? (
              <p>{fileInfo || '请选择 .apkg 文件'}</p>
            ) : (
              <>
                <textarea
                  aria-label="卡片文本"
                  className="ui-textarea w-full font-mono text-xs"
                  rows={result ? 2 : 6}
                  value={text}
                  onChange={(e) => reset(e.target.value, sourceScope)}
                  placeholder={format === 'tsv' ? '正面\t背面\t标签' : 'Q: 问题\nA: 答案\nTags: 标签\n---'}
                />
                {format === 'tsv' && !text && (
                  <button className="ui-btn ui-btn-sm" onClick={() => reset(example)}>
                    填入 TSV 示例
                  </button>
                )}
              </>
            )}
            {tooLong && <Notice tone="warn">文本超过 2 MiB，请分批导入。</Notice>}
            {format !== 'markdown' && fields.length > 0 && (
              <div>
                <p className="mb-1 text-xs text-muted">
                  调整列号会应用到所有笔记。{format === 'apkg' && '笔记自带标签始终保留，字段名按样例显示。'}
                </p>
                <div className="grid grid-cols-3 gap-2">
                  {(Object.keys(labels) as (keyof Columns)[]).map((key) => (
                    <label key={key}>
                      {labels[key]}列
                      <select
                        className="ui-select w-full"
                        value={cols[key]}
                        onChange={(e) => {
                          setMapping({ ...cols, [key]: Number(e.target.value) })
                          setResult(undefined)
                          setPicks([])
                        }}
                      >
                        {key !== 'front' && <option value={0}>忽略</option>}
                        {fields.map((f, i) => (
                          <option key={i} value={i + 1}>
                            {i + 1} · {f}
                          </option>
                        ))}
                      </select>
                    </label>
                  ))}
                </div>
              </div>
            )}
            <button
              className="ui-btn"
              disabled={!text.trim() || tooLong || !decks.some((d) => d.id === target)}
              onClick={() => void run(inspect)}
            >
              {result?.preview ? '重新预检' : '预检卡片'}
            </button>
            <PreviewTasks kinds={['cards']} scope={sourceScope} disabled={busy}
              input={text.trim() && !tooLong && decks.some(d => d.id === target) ? { kind:'cards',format,deck_id:target,text,mapping } : undefined}
              deliver={(value,scope) => {
                if (busy || value.kind !== 'cards' || !decks.some(d => d.id === value.input.deck_id)) return false
                reset(value.input.text,scope)
                setFormat(value.input.format)
                setTarget(value.input.deck_id)
                setMapping(value.input.mapping)
                if (value.input.format === 'apkg') setFileInfo('已恢复加密卡包')
                display(value.data)
                return true
              }} />
            {result?.preview && (
              <>
                {!!result.media && <Notice tone="warn">卡包中有 {result.media} 个媒体文件，本次均不导入。</Notice>}
                <CardRows key={result.preview.digest} rows={result.preview.rows} picks={picks} choose={setPicks} />
                <button className="ui-btn ui-btn-primary" disabled={!chosen.length} onClick={() => void run(commit)}>
                  确认导入 {chosen.length} 条
                </button>
              </>
            )}
          </>
        )}
        {mode === 'import' && result?.id && (
          <>
            <p>
              {result.replayed ? '已处理过该批次，未重复写入。' : '已处理 ' + result.ids?.length + ' 张卡片。'} 批次{' '}
              {result.id.slice(0, 10)}
            </p>
            <div className="flex flex-wrap gap-2">
              <button className="ui-btn ui-btn-primary" onClick={() => locate(result.ids || [])}>
                查看本批卡片
              </button>
              <button
                className="ui-btn"
                onClick={() => {
                  reset()
                  setMode('history')
                }}
              >
                查看导入记录
              </button>
            </div>
          </>
        )}
        {mode === 'export' && (
          <>
            <p>将导出 {initial.ids?.length || 0} 张普通卡片，仅含正反面、卡型和标签。请先检查文字中的私人信息。</p>
            <p className="text-xs text-muted">
              不含来源信息、私人牌组名、附件和学习记录。
              {format === 'markdown' ? '问答分隔符和复杂排版可能需要手动调整。' : '标签内的空格会替换为下划线。'}
              {format === 'apkg' && '使用统一牌组和内置模板。'}
              {format === 'tsv' && '导入 Anki 时请核对笔记类型，概念卡使用 Practice Concept。'}
            </p>
            {!result?.document ? (
              <button className="ui-btn ui-btn-primary" onClick={() => void run(inspect)}>
                预览导出
              </button>
            ) : (
              <>
                {format !== 'apkg' && (
                  <details>
                    <summary>查看实际导出文本</summary>
                    <pre className="max-h-48 overflow-auto whitespace-pre-wrap text-xs">{result.document}</pre>
                  </details>
                )}
                <div className="max-h-[45vh] space-y-2 overflow-auto">
                  {result.items?.map((item, i) => (
                    <article className="whitespace-pre-wrap rounded-xl bg-canvas p-3" key={i}>
                      <strong>{item.front}</strong>
                      <p>{item.back}</p>
                      <p className="text-xs text-muted">
                        {CARD_KIND_LABEL[item.kind]} · {item.tags?.join('、')}
                      </p>
                    </article>
                  ))}
                </div>
                <button
                  className="ui-btn ui-btn-primary"
                  onClick={() => void run(async () => saveFile(result.document!, format))}
                >
                  下载 {formats[format]}
                </button>
              </>
            )}
          </>
        )}
        {mode === 'history' && (
          <>
            <button
              className="ui-btn ui-btn-sm"
              onClick={() => {
                setError('')
                setRetry((n) => n + 1)
              }}
            >
              刷新记录
            </button>
            {!history && !error && <p>正在核对卡片…</p>}
            {history?.length === 0 && <p>暂无卡片导入记录。</p>}
            {history?.map((b) => (
              <article key={b.id} className="space-y-2 rounded-xl bg-canvas p-3">
                <p>
                  批次 {b.id.slice(0, 10)} · 新建 {b.created} 张 · 追加标签 {b.merged} 张
                </p>
                {!b.undone && (
                  <button className="ui-btn ui-btn-sm" onClick={() => locate(b.ids)}>
                    查看本批卡片
                  </button>
                )}
                {b.undone ? (
                  <p>已撤销导入。收回的卡片可在「已收回」中找回。</p>
                ) : b.reason ? (
                  <Notice tone="warn">{b.reason}</Notice>
                ) : undo !== b.id ? (
                  <button className="ui-btn ui-btn-sm" onClick={() => setUndo(b.id)}>
                    撤销这批卡片
                  </button>
                ) : (
                  <div className="space-y-2">
                    <p>本批新建的卡片将移到「已收回」，原有卡片仅移除本次追加的标签。撤销也会同步到其他设备。</p>
                    <button className="ui-btn ui-btn-sm" onClick={() => setUndo('')}>
                      取消
                    </button>
                    <button className="ui-btn ui-btn-sm text-tone-error" onClick={() => void run(() => withdraw(b.id))}>
                      确认撤销
                    </button>
                  </div>
                )}
              </article>
            ))}
          </>
        )}
        {error && <Notice tone="error">{error}</Notice>}
        {busy && <p role="status">正在处理卡片…</p>}
      </fieldset>
    </Dialog>
  )
}
