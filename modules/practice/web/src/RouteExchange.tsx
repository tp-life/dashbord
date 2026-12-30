/** 学习路线包仅在当前工作区对话框中处理。文件、确认勾选及预检结果不写入离线草稿或用户偏好。 */
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { errText } from './shared'
import type { Stage, Chapter } from './RouteOutline'

type GoalRef = { id: string; version: string }
type Source = GoalRef & { conflicts: string[]; goal: { title: string; subject: string; status: string; nodes: unknown[] } }
type Step = Stage & { chapter?: string; minutes: number; requires: string[]; concept?: string; group?: string }
type Route = { title: string; key: string; subject: string; criteria: string; minutes: number; stages: Stage[]; chapters: Chapter[]; steps: Step[] }
type Pack = { checksum: string; items: Route[] }
type Match = { duplicate: boolean; same_name: boolean; concepts?: string[]; targets: (GoalRef & { title: string; subject: string; count: number })[] }
type Choice = { key: string; mode: 'copy' | 'append' | 'skip'; title?: string; target?: string; version?: string }
type Protection = GoalRef & { title: string; count: number; append: boolean; undone: boolean; reason?: string }
type Result = { pack?: Pack; matches?: Match[]; history?: Protection[]; saved: number; repeated: number }
type Props = { items: Source[]; scope: string; rev: number; reload: () => void; close: () => void }
const tabs = { export: '导出路线', import: '导入路线', history: '导入记录' }
type Mode = keyof typeof tabs

/** shareFile 接收已核对的公开清单 Pack，触发一次 JSON 下载，无返回值。浏览器拒绝下载时由对话框提示，临时地址延后释放。 */
function shareFile(pack: Pack) {
  const url = URL.createObjectURL(new Blob([JSON.stringify(pack)], { type: 'application/json;charset=utf-8' }))
  const link = document.createElement('a')
  link.download = 'practice-routes-' + pack.checksum.slice(0, 10) + '.json'
  link.href = url
  try { link.click() } finally { window.setTimeout(() => URL.revokeObjectURL(url), 30000) }
}

/** RouteDetails 接收已预检的模板 Route，返回公开字段、目录和前置依赖。所有输入按纯文字渲染，不解析链接、图片或文件路径。 */
function RouteDetails({ item }: { item: Route }) {
  const steps = new Map(item.steps.map(s => [s.id, s.title]))
  return <details className="min-w-0 break-words text-sm">
    <summary className="cursor-pointer font-medium">{item.title} · {item.subject} · {item.steps.length} 步</summary>
    <div className="mt-2 space-y-2 text-xs">
      <p className="whitespace-pre-wrap">每天 {item.minutes} 分钟 · 验收条件<br/>{item.criteria}</p>
      {item.stages.map(s => <p key={s.id}>{s.title}　{item.chapters.filter(c => c.stage === s.id).map(c => c.title).join(' / ') || '暂无章节'}</p>)}
      <ol className="space-y-1">
        {item.steps.map((s, index) => <li key={s.id}>
          {index + 1}. {s.title} · {s.minutes} 分钟 · {item.chapters.find(c => c.id === s.chapter)?.title || '未分组'}
          {s.concept && ' · ' + s.concept}{s.group && ' (' + s.group + ')'}
          {s.requires.length > 0 && <div className="text-muted">前置步骤　{s.requires.map(id => steps.get(id)).join('、')}</div>}
        </li>)}
      </ol>
    </div>
  </details>
}

/** pickRoute 接收预检模板、目标候选和下拉选项，返回仅含当前操作的提交项。切换方式时清除另一个目标的旧版本，无外部错误。 */
function pickRoute(item: Route, match: Match, value: string): Choice {
  const target = match.targets.find(t => t.id === value)
  if (target) return { key: item.key, mode: 'append', target: target.id, version: target.version }
  if (value === 'copy') return { key: item.key, mode: 'copy', title: match.same_name || match.duplicate ? item.title.slice(0, 112) + '（副本）' : item.title }
  return { key: item.key, mode: 'skip' }
}

/** RouteExchange 接收目标列表、工作区范围、刷新序号及关闭和重载回调，返回导入、导出及保护点对话框。失败保留已核对的输入以便安全重试。 */
export function RouteExchange({ items, scope, rev, reload, close }: Props) {
  const [mode, setMode] = useState<Mode>('import')
  const [selected, setSelected] = useState<GoalRef[]>([])
  const [text, setText] = useState('')
  const [preview, setPreview] = useState<Result>()
  const [choices, setChoices] = useState<Choice[]>([])
  const [history, setHistory] = useState<Protection[]>()
  const [undo, setUndo] = useState<Protection>()
  const [confirmed, setConfirmed] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [retry, setRetry] = useState(0)
  const lock = useRef(false)
  const sources = items.filter(g => !g.conflicts.length && g.goal.status !== 'trashed')
  const stale = selected.some(s => !sources.some(g => s.id === g.id && s.version === g.version))
  const count = choices.filter(c => c.mode !== 'skip').length
  const pack = preview?.pack

  /** request 接收动作及参数 object，异步返回当前身份下的处理结果。工作区不符或断网时抛错，绝不自动降级为无范围写入。 */
  function request(body: object) {
    return api<Result>('/api/practice/goals/exchange', { method: 'POST', headers: { 'X-Practice-Scope': scope }, body: JSON.stringify(body) })
  }
  // 其他设备的学习或资料引用足以使撤销失效。新快照抵达前撤销按钮保持禁用，旧请求不得覆盖新结果。
  useEffect(() => {
    if (mode !== 'history') return
    let expired = false
    setUndo(undefined); setHistory(undefined)
    request({ action: 'history' }).then(r => { if (!expired) setHistory(r.history ?? []) })
      .catch(e => { if (!expired) setError(errText(e, '路线包处理失败，请重试')) })
    return () => { expired = true }
  }, [mode, rev, retry, scope])

  /** reset 无参数，清空与先前文件或选择绑定的授权和反馈，无返回值。每次更换输入必须再次核对。 */
  function reset() {
    setPreview(undefined); setChoices([]); setConfirmed(false); setUndo(undefined); setError(''); setNotice('')
  }
  /** run 接收异步操作函数，串行执行并在当前面板显示错误，无返回值。同步锁阻止一次渲染期间双击重复提交。 */
  async function run(task: () => Promise<void>) {
    if (lock.current) return
    lock.current = true; setBusy(true); setError(''); setNotice('')
    try { await task() } catch (e) { setError(errText(e, '路线包处理失败，请重试')) } finally { lock.current = false; setBusy(false) }
  }
  /** read 接收本机文件 File，异步返回空。超限或无效编码时禁止沿用旧文件的预检结果。 */
  async function read(file: File) {
    reset(); setText('')
    if (file.size > 2 * 1024 * 1024) throw new Error('请选择 2 MB 以内的路线包')
    setText(new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer()))
  }
  /** inspect 无参数，按当前页异步请求导出预览或文件校验，返回空。存在重复、同名冲突的条目默认跳过，错误交给 run。 */
  async function inspect() {
    reset()
    const response = await request(mode === 'export' ? { action: 'export', scope: selected } : { action: 'preview', document: text })
    if (response.matches && response.pack) {
      const entries = response.pack.items
      setChoices(response.matches.map((match, i) => pickRoute(entries[i], match, match.duplicate || match.same_name ? 'skip' : 'copy')))
    }
    setPreview(response)
  }
  /** commit 无参数，异步确认导入或撤销，返回空。网络中断后保留同一文件、版本和选择，重试由服务端核对原操作号。 */
  async function commit() {
    const result = await request(undo ? { action: 'undo', confirm: true, undo: { id: undo.id, version: undo.version } }
      : { action: 'import', confirm: true, document: text, choices })
    reset()
    if (undo) { setNotice(result.saved ? '已撤销这次路线导入' : '这次导入已经撤销'); setRetry(n => n + 1) }
    else setNotice('已导入 ' + result.saved + ' 条路线，已有记录 ' + result.repeated + ' 条。可在导入记录中逐条撤销。')
    if (result.saved) reload()
  }
  /** change 接收行号 number 和本次选择 Choice，更新本行并撤回先前确认，无返回值或外部错误。 */
  function change(i: number, choice: Choice) {
    setChoices(choices.map((c, n) => i === n ? choice : c)); setConfirmed(false); setError('')
  }
  return <Dialog open title="路线包" description="分享学习路线的结构和验收条件。每包最多 20 条路线，文件上限 2 MB。"
    onClose={() => { if (!busy) close() }} footer={<>
      <button className="ui-btn" disabled={busy} onClick={close}>关闭</button>
      {mode !== 'history' && <button className="ui-btn" disabled={busy || (mode === 'export' ? !selected.length || stale : !text.trim())} onClick={() => run(inspect)}>
        {mode === 'export' ? '预览公开内容' : '预检路线包'}</button>}
      {mode === 'export' && pack && <button className="ui-btn ui-btn-primary" disabled={busy || !confirmed || stale} onClick={() => run(async () => { shareFile(pack); setNotice('已请求下载路线包') })}>下载 JSON</button>}
      {mode === 'import' && pack && <button className="ui-btn ui-btn-primary" disabled={busy || !count || !confirmed} onClick={() => run(commit)}>确认导入 {count} 条</button>}
      {mode === 'history' && undo && <button className="ui-btn ui-btn-danger" disabled={busy} onClick={() => run(commit)}>确认撤销导入</button>}
    </>}>
    <div className="space-y-3 break-words text-sm">
      <div className="flex flex-wrap gap-2">
        {(Object.keys(tabs) as Mode[]).map(tab => <button key={tab} className={'ui-btn ui-btn-sm ' + (mode === tab ? 'ui-btn-primary' : '')}
          aria-pressed={mode === tab} disabled={busy} onClick={() => { reset(); setMode(tab); setSelected([]); setText('') }}>{tabs[tab]}</button>)}
      </div>
      {error && <Notice tone="error">{error}</Notice>}
      {notice && <p role="status">{notice}</p>}
      {busy && <p role="status">正在处理路线包…</p>}
      <fieldset disabled={busy} className="min-w-0 space-y-3">
        {mode === 'export' && <>
          <p className="text-xs text-muted">只列出没有待处理分支的目标。已排除原编号、来源定位、附件、日程日期、评分、进度和学习记录。请核对手填文字中的私人信息。</p>
          {stale && <Notice tone="warn">所选目标已变化，请重新选择。<button className="underline" onClick={() => { reset(); setSelected([]) }}>清空选择</button></Notice>}
          <div className="max-h-44 space-y-1 overflow-y-auto">
            {!sources.length && <p>暂无可导出的目标</p>}
            {sources.map(g => {
              const chosen = selected.some(s => s.id === g.id)
              return <label className="flex items-start gap-2 py-1" key={g.id}><input type="checkbox" checked={chosen} disabled={!chosen && selected.length >= 20}
                onChange={() => { reset(); setSelected(chosen ? selected.filter(s => s.id !== g.id) : [...selected, { id: g.id, version: g.version }]) }} />
                {g.goal.title} · {g.goal.subject} · {g.goal.nodes.length} 步</label>
            })}
          </div>
        </>}
        {mode === 'import' && <>
          <input type="file" className="w-full" aria-label="选择路线包" accept=".json,application/json" onChange={e => {
            const file = e.target.files?.[0]
            e.target.value = ''
            if (file) void run(() => read(file))
          }}/>
          <textarea className="ui-input min-h-20 w-full font-mono text-xs" placeholder="或粘贴 practice.routes.v1 JSON" aria-label="路线包内容" value={text}
            onChange={e => { reset(); setText(e.target.value) }}/>
          <p className="text-xs text-muted">仅读取纯文本路线，无附件。校验值只能检查文件完整性，请确认发布者可信。新目标从进行中开始，既有日计划保持不变。</p>
        </>}
        {pack && <>
          <p className="text-xs text-muted">已校验 {pack.items.length} 条路线 · SHA-256　{pack.checksum.slice(0, 16)}…</p>
          {mode === 'import' && <p className="text-xs text-muted">同名或重复项默认跳过。追加只添加目录和步骤，沿用目标原有的学科、时长与验收条件。每个目标限追加一次，同名知识点保持独立。</p>}
          <div className="max-h-[36vh] space-y-2 overflow-y-auto">
            {pack.items.map((item,i) => {
              const match = preview?.matches?.[i], choice = choices[i]
              return <div key={item.key} className="space-y-2 rounded-lg bg-canvas p-3">
                <RouteDetails item={item}/>
                {match && choice && <>
                  <p className="text-xs">{match.duplicate ? '内容相同或已有导入记录' : match.same_name ? '存在同名路线' : '新路线'}
                    {match.concepts?.length ? ' · 同名知识点　' + match.concepts.join('、') : ''}</p>
                  <select className="ui-select w-full" aria-label={'第 ' + (i + 1) + ' 条路线处理方式'} value={choice.target ?? choice.mode} onChange={e => change(i, pickRoute(item,match,e.target.value))}>
                    <option value="skip">跳过</option><option value="copy">新建独立副本</option>
                    {match.targets.map(t => <option key={t.id} value={t.id}>追加至 {t.title} · {t.subject} · {t.count} 步 · {t.id.slice(0,8)}</option>)}
                  </select>
                  {choice.mode === 'copy' && <input className="ui-input w-full" aria-label={'第 ' + (i + 1) + ' 条副本标题'} maxLength={120} value={choice.title} onChange={e => change(i,{ ...choice, title: e.target.value })}/>}
                </>}
              </div>
            })}
          </div>
          {mode === 'export' && <details><summary className="cursor-pointer">查看完整文件</summary><pre className="max-h-48 overflow-auto whitespace-pre-wrap break-all text-xs">{JSON.stringify(pack, null, 2)}</pre></details>}
          <label className="flex items-start gap-2"><input type="checkbox" checked={confirmed} onChange={e => setConfirmed(e.target.checked)}/>
            {mode === 'export' ? '我已核对公开文字，并有权分享这些内容' : '我已核对所选路线、目标和追加范围'}</label>
        </>}
        {mode === 'history' && <>
          <button className="ui-btn ui-btn-sm" onClick={() => { reset(); setRetry(n => n + 1) }}>刷新记录</button>
          {!history && !error && <p>正在核对保护点…</p>}
          {history && !history.length && <p>还没有导入记录</p>}
          {history?.map(p => <div className="space-y-2 rounded-lg bg-canvas p-3" key={p.id}>
            <strong>{p.title}</strong> · {p.append ? '追加' : '新建'} {p.count} 步 · {p.id.slice(0,8)}
            {p.undone ? <p>已撤销</p> : p.reason ? <p className="text-xs text-muted">{p.reason}</p> : undo?.id === p.id ?
              <p>{p.append ? '将恢复追加前的目标版本。' : '将把新建目标移至回收站。'}<button className="underline" onClick={() => setUndo(undefined)}>取消撤销</button></p> :
              <button className="ui-btn ui-btn-sm ml-2" onClick={() => setUndo(p)}>撤销导入</button>}
          </div>)}
        </>}
      </fieldset>
    </div>
  </Dialog>
}
