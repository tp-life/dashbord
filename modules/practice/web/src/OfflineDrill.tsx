/** 专项题面的显式下载与独立作答。复用在线题型和提交队列，按本人选定范围顺序作答，离线不推断成绩、不请求提示。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { ResponseInput, kinds, useSubmitKey } from './ExerciseFields'
import { drillName, type DrillCopy, type DrillRange } from './drillDownload'
import type { useDrillOutbox } from './drillOutbox'
import { Card, Notice } from './runtime'
import { errText } from './shared'

type Queue = ReturnType<typeof useDrillOutbox>
const grades = { again: '没想起来', hard: '困难', good: '基本掌握', easy: '轻松' }

/** DrillDownload 接收训练队列和服务端可核对的分支范围，返回本机试卷管理面板。下载或清理失败时保留旧副本和全部待交操作。 */
export function DrillDownload({ queue, range }: { queue: Queue; range?: DrillRange }) {
  const [size, setSize] = useState(0)
  const [busy, wait] = useState(false)
  const [message, report] = useState('')
  const [count, choose] = useState(1)
  const [limit, setLimit] = useState(512)
  const name = queue.scope ? drillName(queue.scope) : ''
  const available = range ? range.total - range.position + 1 : 0
  const generation = useRef(0)
  useEffect(() => {
    // 切题、切换身份或退出页面时撤销上次选择。晚到的旧请求不得替换用户在另一处选定的试卷。
    generation.current++
    choose(1); report(''); wait(false)
    return () => { generation.current++ }
  }, [name,range?.head])
  useEffect(() => {
    /** scan 无参数，外部变更或回执到达后估计当前密文占用。无存储权限时仍保留在线作答入口。 */
    function scan() {
      try { setSize(name ? Math.ceil((localStorage.getItem(name)?.length ?? 0) / 512) : 0) }
      catch { report('本机存储不可用。') }
    }
    scan()
    window.addEventListener('storage', scan)
    return () => window.removeEventListener('storage', scan)
  }, [name, queue.sending])
  /** change 接收是否清理，异步写入核对后的范围或仅移除用户已确认的下载。容量、并发和网络错误在原页展示。 */
  async function change(remove: boolean) {
    if (!name || busy) return
    const mine = ++generation.current
    wait(true); report('')
    try {
      const before = localStorage.getItem(name)
      const pending = Object.keys(localStorage).filter(k => k.startsWith('practice.drill.v1.' + queue.scope + '.')).length
      if (before && !window.confirm((remove ? '清理' : '替换') + '本机专项题面？' + pending + ' 条待交操作仍会保留。')) return
      if (remove) {
        if (before !== localStorage.getItem(name)) throw new Error('下载已变化，请重新核对。')
        localStorage.removeItem(name); setSize(0); report('已清理本机专项题面。')
      } else if (range) {
        await queue.download(range, count, limit, before, () => generation.current === mine)
        if (mine !== generation.current) return
        setSize(Math.ceil((localStorage.getItem(name)?.length ?? 0) / 512))
        report((count === 1 ? '已加密下载本题。' : '已加密下载 ' + count + ' 题。') + '请在今日页开启离线启动。')
      }
    } catch (error) {
      if (mine === generation.current) report(errText(error, '操作失败，请检查本机空间。'))
    } finally { if (mine === generation.current) wait(false) }
  }
  if (!name || !size && !range) return null
  return <details className="mb-3 space-y-2 text-sm">
    <summary className="cursor-pointer text-muted">离线专项题 · {size ? '本机约 ' + size + ' KiB' : '未下载'}</summary>
    <p>本机只保留一批。下载题面、选项和当前题已保存的回答，提示和参考答案不下载。新输入请先保存进度。</p>
    {range && <fieldset className="min-w-0 space-y-2" disabled={busy || queue.sending}>
      <div className="flex flex-wrap items-end gap-2">
        <label>从第 {range.position} 题开始
          <select aria-label="下载题数" className="ui-select block" value={count} onChange={e => choose(Number(e.target.value))}>
            {Array.from({length: available}, (_,i) => <option key={i} value={i+1}>{i === 0 ? '仅当前题' : i+1 === available ? '全部剩余 ' + available + ' 题' : '连续 ' + (i+1) + ' 题'}</option>)}
          </select>
        </label>
        <label>本批占用上限
          <select aria-label="专项下载上限" className="ui-select block" value={limit} onChange={e => setLimit(Number(e.target.value))}>
            {[128,512,1024,2048].map(n => <option key={n} value={n}>{n} KiB</option>)}
          </select>
        </label>
      </div>
      {count > 1 && <p>将下载第 {range.position} 至 {range.position+count-1} 题，共 {range.total} 题。离线可依次作答，联网确认后查看反馈。</p>}
      <button className="ui-btn" onClick={() => void change(false)}>{count === 1 ? '下载当前题' : '下载这 ' + count + ' 题'}</button>
    </fieldset>}
    {!!size && <button className="ui-btn" disabled={busy} onClick={() => void change(true)}>清理专项题面</button>}
    {message && <p role="status">{message}</p>}
  </details>
}

/** ContinuePaper 接收当前待交编号、队列和打开回调，返回同一分支的续做入口。未下载、解密失败或提交已确认时保留原在线流程。 */
export function ContinuePaper({ submitted, queue, open }: { submitted: string; queue: Queue; open: () => void }) {
  const [ready, setReady] = useState('')
  const { currentPaper, sending } = queue
  useEffect(() => {
    let stale = false
    if (sending) return
    // 只接受从当前提交推演出的后继。避免用户等待回执时看到另一份试卷或并发分支的回答。
    currentPaper().then(paper => {
      if (!stale) setReady(paper?.current && paper.applied.includes(submitted) ? submitted : '')
    }).catch(() => { if (!stale) setReady('') })
    return () => { stale = true }
  }, [submitted, currentPaper, sending])
  if (sending || ready !== submitted) return null
  return <button className="ui-btn ui-btn-primary" onClick={open}>继续已下载的试卷</button>
}

/** OfflineDrill 接收解锁范围、队列、离开保护回调、刷新序号和可选的当前训练编号，返回当前可答题及补交状态。损坏或竞争时等待核对。 */
export function OfflineDrill({ scope, queue, rev, protect, session }: { protect: (dirty: boolean) => void; scope: string; queue: Queue; rev: number; session?: string }) {
  const [paper, display] = useState<Awaited<ReturnType<Queue['currentPaper']>>>()
  const [error, report] = useState('')
  const [revision, update] = useState(0)
  const { currentPaper } = queue
  const editing = useRef(false)
  const [moved, conflict] = useState(false)
  // 只在本题输入未落盘时保留旧表单。本人提交成功会主动解除保护，其他标签则必须等待本人核对。
  const guard = useCallback((dirty: boolean) => {
    editing.current = dirty
    protect(dirty)
  }, [protect])
  /** reload 无参数，在本人确认放弃旧输入后重新定位原试卷。取消时保留当前表单，无返回值。 */
  function reload() {
    if (editing.current && !window.confirm('重新读取会放弃未保存的回答，已复制需要的内容？')) return
    guard(false)
    update(n => n + 1)
  }
  const chain = queue.tickets.map(t => t.command.id + (t.rejected ? '!' : '')).join(',')
  useEffect(() => {
    /** storage 接收其他标签的变更，只有本批下载或整站清理需要重读，无返回值或网络副作用。 */
    function storage(event: StorageEvent) {
      if (!event.key || event.key === drillName(scope)) update(n => n + 1)
    }
    window.addEventListener('storage', storage)
    return () => window.removeEventListener('storage', storage)
  }, [scope])
  useEffect(() => {
    let stale = false
    currentPaper().then(value => {
      if (stale) return
      if (editing.current && value?.current?.head !== paper?.current?.head) { conflict(true); return }
      conflict(false); display(value); report('')
    }).catch(reason => {
      if (!stale) report(errText(reason,'试卷暂时无法读取，请联网核对。'))
    })
    return () => { stale = true }
  }, [currentPaper, chain, scope, rev, revision, paper?.current?.head])
  const copy = !session || paper?.current?.session === session ? paper?.current : undefined
  const rejected = queue.tickets.filter(t => t.rejected)
  return <Card title="离线专项训练" description={'待确认 ' + queue.tickets.length + ' 条'}>
    <div className="space-y-3 text-sm">
      {(error || queue.message) && <Notice tone="error">{error || queue.message}</Notice>}
      {moved && <Notice>其他页面已更新这批题目，请先复制未保存的回答。</Notice>}
      {(!!error || moved) && <button className="ui-btn" onClick={reload}>重新读取试卷</button>}
      {!!queue.broken && <p>{queue.broken} 条作答无法解密，已保留原件。</p>}
      {!!rejected.length && <p>{rejected.length} 条作答未被接受，请联网到专项训练核对原稿。</p>}
      {!copy ? <p role="status">{paper?.message || (session ? '当前训练没有更多已下载题目，可返回列表核对进度。' : '联网进入非限时练习，可下载当前题或连续多题。')}</p> :
        <fieldset disabled={!!error || moved} className="min-w-0">
          <Answer protect={guard} key={copy.head} copy={copy} queue={queue}
            draft={queue.tickets.find(t => t.command.id === copy.head && t.command.action === 'draft')?.command} />
        </fieldset>}
    </div>
  </Card>
}

/** Answer 接收单题副本、待交接口、离开保护回调及最近草稿。返回手动保存与交卷表单，提交失败保留回答，草稿回执更新时保留正在输入的内容。 */
function Answer({ copy, queue, draft, protect }: { protect: (dirty: boolean) => void; copy: DrillCopy; queue: Queue; draft?: Queue['tickets'][number]['command'] }) {
  const { submit, submitKey } = useSubmitKey()
  const [answer, change] = useState(draft?.answer ?? copy.answer ?? '')
  const [raw, grade] = useState(draft?.raw ?? copy.raw ?? '')
  const [unsure, flag] = useState(draft?.unsure ?? copy.unsure ?? false)
  const [busy, wait] = useState(false)
  const [error, report] = useState('')
  const dirty = answer !== (draft?.answer ?? copy.answer ?? '') || raw !== (draft?.raw ?? copy.raw ?? '') ||
    unsure !== (draft?.unsure ?? copy.unsure ?? false)
  useEffect(() => {
    protect(dirty)
    /** warn 接收浏览器离开事件。最新输入尚未保存时请求系统确认，禁止把临时输入冒充已提交作答。 */
    function warn(event: BeforeUnloadEvent) { event.preventDefault(); event.returnValue = true }
    if (dirty) window.addEventListener('beforeunload', warn)
    return () => {
      protect(false)
      window.removeEventListener('beforeunload', warn)
    }
  }, [dirty, protect])
  /** save 接收草稿或提交意图，异步等待密文落盘。保留原分支编号，重连后服务端确认才能产生正式成绩。 */
  async function save(action: 'draft' | 'submit') {
    if (busy) return
    // 正式作答按 UTF-8 字节限制，离线先拦截超限内容，避免连带拒绝后续已答题。
    if (new TextEncoder().encode(answer).length > 8192) { report('回答超过 8192 字节，请缩短后再保存。'); return }
    wait(true); report('')
    try {
      if (!await queue.enqueue({ session: copy.session, question: copy.question.id, title: copy.title,
        command: { action, base: copy.head, answer, raw, unsure } }, true)) throw new Error('原身份已失效')
      protect(false)
    } catch (reason) { report(errText(reason, '作答保存失败，请保留当前输入。')) }
    finally { wait(false) }
  }
  return <fieldset disabled={busy || queue.sending} className="min-w-0 space-y-3 break-words">
    <strong>{copy.title} · {copy.question.subject && copy.question.subject + ' · '}{kinds[copy.question.kind]} · 第 {copy.question.version} 版</strong>
    {!!copy.position && <div className="text-xs text-muted">试卷共 {copy.total} 题 · 本批还可作答 {(copy.next?.length ?? 0)+1} 题 · 未下载 {(copy.total ?? 0)-copy.position-(copy.next?.length ?? 0)} 题</div>}
    <p className="whitespace-pre-wrap">{copy.question.prompt}</p>
    <div onKeyDown={submitKey}><ResponseInput q={copy.question} value={answer} change={change} /></div>
    <div onKeyDown={submitKey} className="flex flex-wrap gap-2">自评
      {Object.entries(grades).map(([id, label]) => <button key={id} aria-pressed={raw === id}
        className={'ui-btn min-h-11 ' + (raw === id ? 'ui-btn-primary' : '')} onClick={() => grade(id)}>{label}</button>)}
    </div>
    <label className="flex gap-2"><input type="checkbox" checked={unsure} onChange={e => flag(e.target.checked)} />不确定或参考了外部资料，稍后独立复测</label>
    {error && <Notice tone="error">{error}</Notice>}
    <p className="text-muted">{draft && '上次保存的回答待确认。'}离开或锁屏前请保存进度。自评后可按 Ctrl / ⌘ + Enter 提交。{copy.next?.length ? '提交后继续下一题。' : '本题是本次下载的最后一题。'}联网后查看反馈。</p>
    <button className="ui-btn mr-2" onClick={() => void save('draft')}>保存进度</button>
    <button ref={submit} aria-keyshortcuts="Control+Enter Meta+Enter" className="ui-btn ui-btn-primary" disabled={!answer.trim() || !raw} onClick={() => void save('submit')}>提交回答</button>
  </fieldset>
}
