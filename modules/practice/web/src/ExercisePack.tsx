/** 专项题包只在当前页面暂存。预览与确认使用同一份原始文本，输入改变后必须重新核对，不将文件写入离线作答队列。 */
import { Extension } from './StudyExtensions'
import { useRef, useState } from 'react'
import { api, Card, Notice } from './runtime'
import { errText } from './shared'
import { kinds } from './ExerciseFields'

const sample = JSON.stringify({ format: 'practice.exercises.v1', items: [
  { subject: '数学', kind: 'single', prompt: '下列哪个数是偶数？', options: ['3', '4'], key: 'B', hint: '用 2 去除。', reason: '4 除以 2 的余数为 0。' },
  { kind: 'blank', prompt: '一周有几天？', key: '7\n七', hint: '从周一数到周日。', reason: '一个完整星期有七天。' },
] }, null, 2)

const names = { new: '新增', duplicate: '内容重复，跳过', conflict: '题面相同，勾选后另存', invalid: '格式错误，跳过' }
type Row = { subject?: string; kind: string; prompt: string; options?: string[]; status: keyof typeof names; detail?: string }
type Result = { rows: Row[]; added: string[] }
type Props = { scope?: string; close: (added?: string[]) => void; remaining: number }

/** ExercisePack 接收当前工作区标识、关闭回调和组卷余量，返回导入页。读取或请求错误在原页显示，保留可修正的文本。 */
export function ExercisePack({ scope, close, remaining }: Props) {
  const [source, setSource] = useState('')
  const [fileName, setFileName] = useState('')
  const [showSource, setShowSource] = useState(true)
  const [rows, setRows] = useState<Row[]>()
  const [picks, setPicks] = useState<number[]>([])
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const locked = useRef(false)
  const [added, setAdded] = useState<string[]>()

  /** edit 接收题包文本，清空对旧版本的选择和确认，无返回值。原始文本只保留在本页内存。 */
  function edit(value: string) {
    setSource(value)
    setRows(undefined)
    setPicks([])
    setError('')
  }

  /** load 接收用户选择的文件，返回读取完成的异步信号。先检查大小，再严格解码 UTF-8，损坏时不覆盖已有内容。 */
  async function load(file?: File) {
    if (!file || locked.current) return
    locked.current = true
    setBusy(true)
    try {
      if (file.size > 1024 * 1024) throw new Error('文件超过 1 MiB，请拆成较小的题包。')
      // 外部题包中包含完整答案，选择文件后默认只显示题面预览。需要修正时由本人展开原文。
      edit(new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer()))
      setFileName(file.name)
      setShowSource(false)
    } catch {
      setError('读取失败，请选择不超过 1 MiB 的 UTF-8 JSON 文件。')
    } finally {
      locked.current = false
      setBusy(false)
    }
  }

  /** request 接收是否正式写入的标志 commit，返回异步结果。同步互斥避免重复点击，回执不明时让用户重新预览。 */
  async function request(commit: boolean) {
    if (locked.current || (commit && (!rows || !picks.length))) return
    locked.current = true
    setBusy(true)
    setError('')
    try {
      // 原始题序参与题组排列。取消再勾选仍保持文件顺序，不按最后点击的先后排序。
      const choices = commit ? rows?.flatMap((r, i) => picks.includes(i) ? [{ row: i + 1, status: r.status }] : []) : undefined
      const result = await api<Result>('/api/practice/training?pack=1', {
        method: 'POST', headers: scope ? { 'X-Practice-Scope': scope } : undefined,
        body: JSON.stringify({ document: source, choices }),
      })
      if (commit) {
        edit('')
        setAdded(result.added)
      } else {
        setRows(result.rows)
        setPicks(result.rows.flatMap((r, i) => r.status === 'new' ? [i] : []))
      }
    } catch (e) {
      setRows(undefined)
      setPicks([])
      setError(errText(e, '未取得回执，请重新预览。相同题目不会重复保存。'))
    } finally {
      locked.current = false
      setBusy(false)
    }
  }

  if (added) return <Card title={'已导入 ' + added.length + ' 题'} description="相同内容已跳过，原有题目和作答保持不变。">
    <div className="flex flex-wrap gap-2">
      {added.length > 0 && added.length <= remaining && <button className="ui-btn ui-btn-primary" onClick={() => close(added)}>加入本次组卷</button>}
      {added.length > remaining && <p className="text-sm">本次组卷还可加入 {remaining} 题，请返回后按需勾选。</p>}
      <button className="ui-btn" onClick={() => close()}>返回题库</button>
    </div>
  </Card>
  return <Card title="批量导入题目" description="仅导入有权使用的题目。预览会将题包提交给当前工作台，不调用模型。确认后题目随学习同步与备份。">
    <fieldset className="min-w-0 space-y-3 text-sm" disabled={busy}>
      <div className="flex flex-wrap items-center gap-3">
        <input className="max-w-full" aria-label="选择 JSON 题包" type="file" accept=".json,application/json"
          onChange={e => { void load(e.target.files?.[0]); e.target.value = '' }} />
        <a className="underline" download="practice-exercises.json" href={'data:application/json;charset=utf-8,' + encodeURIComponent(sample)}>下载示例</a>
        <Extension name="share"><a className="underline" href="#practice/share">导出题包</a></Extension>
      </div>
      <p className="text-xs text-muted">可选字段 subject 用于按学科组卷，最多 40 字。导出时在学习分享包中只选「练习题」，预览并核对后下载专项训练题包。离开本页前请保留尚未导入的内容。</p>
      <details>
        <summary className="cursor-pointer">格式说明与样例</summary>
        <p className="my-2">UTF-8 JSON，每包 1 至 50 题，最多 1 MiB。题型为 single 单选、multi 多选、judge 判断、blank 填空、short 简答或 teach 费曼讲解。仅选择题填写 2 至 8 个选项，答案按升序写字母，如 AC。判断题填“对”或“错”。填空题的等价答案按行分隔。</p>
        <pre className="overflow-auto whitespace-pre-wrap break-all rounded-lg bg-black/5 p-3 text-xs">{sample}</pre>
      </details>
      {fileName && <div className="flex flex-wrap items-center gap-2">
        <span className="break-all">{fileName}</span>
        <button className="ui-btn ui-btn-sm" aria-expanded={showSource} onClick={() => setShowSource(!showSource)}>
          {showSource ? '收起原文' : '编辑原文（含答案）'}
        </button>
      </div>}
      {showSource && <textarea rows={6} className="ui-textarea w-full font-mono text-xs" aria-label="JSON 题包内容" placeholder="选择文件或粘贴 JSON 题包" value={source} onChange={e => edit(e.target.value)} />}
      <p className="text-xs text-muted">如已读过原文中的答案，作答时请勾选“不确定或参考了外部资料”，稍后再独立复测。</p>
      {error && <Notice tone="error">{error}</Notice>}
      {rows && <>
        <p>共 {rows.length} 题 · 已选 {picks.length} 题 · 相同题面默认跳过，勾选后会保留两份。可直接修改上方内容再预览。</p>
        <div className="max-h-80 divide-y divide-hairline overflow-y-auto">{rows.map((r, i) =>
          <label key={i} className="flex items-start gap-2 py-2">
            <input type="checkbox" className="mt-1" disabled={r.status === 'invalid' || r.status === 'duplicate'} checked={picks.includes(i)}
              onChange={e => setPicks(e.target.checked ? [...picks, i] : picks.filter(n => n !== i))} />
            <span className="min-w-0 whitespace-pre-wrap break-all">
              <span className="text-muted">{i + 1} · {r.subject && r.subject + ' · '}{Object.hasOwn(kinds, r.kind) ? kinds[r.kind as keyof typeof kinds] : '未知题型'} · {names[r.status]} {r.detail}</span>
              <br />{r.prompt}{r.options?.length ? '\n' + r.options.join(' / ') : ''}
            </span>
          </label>)}</div>
      </>}
      <div className="flex flex-wrap gap-2">
        <button className="ui-btn" disabled={!source.trim()} onClick={() => request(false)}>预览题包</button>
        {rows && <button className="ui-btn ui-btn-primary" disabled={!picks.length} onClick={() => request(true)}>确认导入 {picks.length} 题</button>}
        <button className="ui-btn" onClick={() => close()}>取消导入</button>
      </div>
    </fieldset>
  </Card>
}

/** 每次导入的保护点只列出实际新增题号和公开题面，后续修订及其他批次依赖在服务端重算。 */
export type PackHistory = { id: string; head: string; hidden: boolean; items: { id: string; prompt: string; revised: boolean; shared: boolean }[] }

/** PackRecords 接收完整批次列表 records 和状态变更回调 change，返回撤销前的逐项对照。版本冲突沿用训练区域的错误提示。 */
export function PackRecords({ records, change }: { records: PackHistory[]; change: (record: PackHistory) => Promise<void> }) {
  return <details className="mt-4 border-t border-hairline pt-3 text-sm">
    <summary className="cursor-pointer">导入记录与撤销 · {records.length} 批</summary>
    <p className="my-2 text-muted">撤销只从选题区移除未修订且未被其他批次使用的题目。进行中的训练、作答与复测均保留。恢复后可重新选题。</p>
    <div className="max-h-80 divide-y divide-hairline overflow-auto">{records.map(record =>
      <details key={record.head} className="py-2">
        <summary className="cursor-pointer break-all">{record.hidden ? '已撤销' : '已导入'} · {record.items.length} 题 · {record.items[0]?.prompt.slice(0, 48)}</summary>
        <ul className="my-2 space-y-1">{record.items.map(row => <li key={row.id} className="break-all">
          <span className="text-muted">{row.revised ? '保留修订' : row.shared ? '其他批次保留' : record.hidden ? '将恢复' : '将移出'} · </span>{row.prompt}
        </li>)}</ul>
        <button className="ui-btn ui-btn-sm" onClick={() => change(record)}>{record.hidden ? '恢复这批题目' : '撤销这批导入'}</button>
      </details>)}</div>
  </details>
}
