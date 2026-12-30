/** 议题交换。每次打开都重新读平台，离线意图与可自动提交的任务草稿使用不同命名空间。 */
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { api, Dialog, Notice, useLiveEvent, useSettingsChanged } from './runtime'
import { draftAccess, type DraftAccess } from './taskDraftVault'
import type { Task } from './api'
import { useResourceSuspension } from './useResourceVisibility'
import {
  changes, keys, selectedIntent, titles, verifyIssuePreview, verifyIssueReceipt,
  type Choices, type Direction, type Fields, type IssueTarget, type Key, type Preview,
} from './issueReceipts'

export type { IssueTarget } from './issueReceipts'
type Intent = { project: string; target: IssueTarget; choices: Choices }
type Entry = Intent & { name: string; ciphertext: string }
const prefix = 'dashbord.projects.issue.v1.'

/** 接收 entry（Entry，用户选中的加密记录），返回它是否仍为本机原值。存储失效时拒绝沿用旧方向。 */
function stillStored(entry: Entry) {
  try { return localStorage.getItem(entry.name) === entry.ciphertext } catch { return false }
}

type Props = {
  project: string; target?: IssueTarget; select: (target?: IssueTarget) => void
  saved: (task: Task) => void
}

/** 接收 access（当前页面密钥）和 intent（仅含标识及方向）。返回已写入的密文记录，空间不足或加密失败时抛错。
 * 每次显式保存都分配独立键，避免一个窗口覆盖另一窗口尚未确认的方向。密文不包含预览、正文和任何授权。
 */
async function storeIntent(access: DraftAccess, intent: Intent): Promise<Entry> {
  const name = prefix + access.scope + '.' + crypto.randomUUID()
  const iv = crypto.getRandomValues(new Uint8Array(12))
  const encoder = new TextEncoder()
  const raw = await crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData: encoder.encode(name) },
    access.key, encoder.encode(JSON.stringify(intent)))
  const ciphertext = btoa(String.fromCharCode(...iv, ...new Uint8Array(raw)))
  localStorage.setItem(name, ciphertext)
  return { ...intent, name, ciphertext }
}

/** 接收 access（本机草稿密钥）、project（项目标识）。返回该项目可读意图和异常计数。
 * 解密失败的条目保留原样，不自动删除，也不将未验证的字段用作请求地址。
 */
async function readIntents(access: DraftAccess, project: string) {
  const entries: Entry[] = []
  let unreadable = 0
  for (const name of Object.keys(localStorage)) {
    if (!name.startsWith(prefix + access.scope + '.')) continue
    try {
      const ciphertext = localStorage.getItem(name)
      if (!ciphertext) continue
      const bytes = Uint8Array.from(atob(ciphertext), c => c.charCodeAt(0))
      const raw = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: bytes.slice(0, 12),
        additionalData: new TextEncoder().encode(name) }, access.key, bytes.slice(12))
      const item: Intent = JSON.parse(new TextDecoder().decode(raw))
      if (!Number.isSafeInteger(item.target.number) || item.target.number <= 0 || !item.target.import_id ||
        !Object.entries(item.choices).every(([key, dir]) => keys.includes(key as Key) && (dir === 'push' || dir === 'pull'))) {
        throw new Error('议题意图格式无效')
      }
      if (item.project === project) entries.push({ ...item, name, ciphertext })
    } catch { unreadable++ }
  }
  return { entries, unreadable }
}

/** 接收 project、target（当前项目与待核对来源）、select 和 saved（选择与回执回调），返回待核对列表与弹窗。
 * 密钥不可用时仍允许在线操作。切换项目后忽略原工作区的异步结果，不自动发送任何保存的意图。
 */
export function IssueExchange({ project, target, select, saved }: Props) {
  const [access, setAccess] = useState<DraftAccess>()
  const [entries, setEntries] = useState<Entry[]>([])
  const [warning, setWarning] = useState('')
  const [restoring, setRestoring] = useState<IssueTarget>()
  const scan = useRef(0)
  const pending = selectedIntent(entries, target)
  // 一条已移除的本机选择不能悄悄变成普通打开，尤其不能在新建场景下默认勾选拉取标题。
  const missing = !!target && restoring === target && !pending
  useLayoutEffect(() => {
    if (missing) {
      select()
      setWarning('这份本机选择已被移除或替换，请重新选择议题。')
    }
    if (!target) setRestoring(undefined)
  }, [missing, target, select])
  const active = useRef<IssueTarget | undefined>(undefined)
  // 加密存储可能在用户切换项目后才完成。新记录仍保存在原项目，迟到的保存不能关闭新窗口。
  useLayoutEffect(() => {
    active.current = target
    return () => { active.current = undefined }
  }, [target])
  useEffect(() => {
    const ctl = new AbortController()
    /** 无参数，返回加载本机意图的异步结果。失败只影响本机保存能力。 */
    async function connect() {
      try {
        const identity = await api<{ scope: string; key: string }>('/api/projects-hub/drafts/v1',
          { cache: 'no-store', signal: ctl.signal, timeoutMs: 5000 })
        const key = await draftAccess(identity)
        if (!ctl.signal.aborted) setAccess(key)
      } catch {
        if (!ctl.signal.aborted) setWarning('本机加密草稿不可用。仍可在线核对议题。')
      }
    }
    void connect()
    return () => ctl.abort()
  }, [project])

  /** 无参数，返回本机列表刷新完成通知。多窗口写入会连续发出事件，只有最后一次扫描可更新界面。
   * 密文未变就保留原对象，避免另一个窗口新增同号选择时重置本窗口已核对的方向和预览。 */
  const refresh = useCallback(async () => {
    if (!access) return
    const seq = ++scan.current
    try {
      const result = await readIntents(access, project)
      if (seq !== scan.current) return
      setEntries(previous => {
        const known = new Map(previous.map(entry => [entry.name, entry]))
        return result.entries.map(entry => {
          const old = known.get(entry.name)
          return old?.ciphertext === entry.ciphertext ? old : entry
        })
      })
      if (result.unreadable) setWarning('部分本机议题选择无法解密，已保留原记录。')
    } catch {
      if (seq === scan.current) setWarning('无法读取本机议题选择，请核对浏览器的存储权限。')
    }
  }, [access, project])

  useEffect(() => {
    if (!access) return
    const scope = prefix + access.scope + '.'
    /** 接收 event（StorageEvent，其他页面的存储变更），无返回值或异常。清空存储时同样撤下旧记录。 */
    function changed(event: StorageEvent) {
      if (event.key === null || event.key.startsWith(scope)) void refresh()
    }
    window.addEventListener('storage', changed)
    window.addEventListener('focus', refresh)
    void refresh()
    // 离开协作页后不再接收其他窗口通知，已经开始的解密也不得恢复旧列表。
    return () => {
      scan.current++
      window.removeEventListener('storage', changed)
      window.removeEventListener('focus', refresh)
    }
  }, [access, refresh])

  /** 接收 entry（已保存的密文快照）。仅移除本次处理的原值，无返回值，存储失败保留核对入口。 */
  function discard(entry: Entry) {
    try {
      if (localStorage.getItem(entry.name) === entry.ciphertext) localStorage.removeItem(entry.name)
      // 当前窗口收不到自己的存储事件。重读也让正在解密的旧扫描失效，防止刚删除的行再次出现。
      void refresh()
    } catch { setWarning('无法删除本机选择。它不会自动执行。') }
  }
  /** 接收 choices（逐字段方向），返回保存结果。先写后删，断电或写满时不丢弃之前的选择。 */
  async function remember(choices: Choices) {
    if (!target || !access) throw new Error('当前无法加密保存，请保留本页')
    // 密文只保存本次选择与两项来源标识。列表候选和关闭版本均需下次在线重读。
    await storeIntent(access, { project, target: { number: target.number, import_id: target.import_id }, choices })
    if (pending) discard(pending)
    else void refresh()
    if (active.current === target) select()
  }
  /** 接收 task（Task，核实过所选字段的任务），无返回值。过期窗口忽略回执，删除失败仍保留本机选择。 */
  function finish(task: Task) {
    if (active.current !== target) return
    if (pending) discard(pending)
    saved(task)
  }
  return <>
    {warning && <p className="text-xs text-muted">{warning}</p>}
    {entries.map(entry => <div className="flex flex-wrap items-center gap-2 text-sm" key={entry.name}>
      <span>议题 #{entry.target.number} · 本机选择待核对 · {keys.filter(key => entry.choices[key])
        .map(key => titles[key] + (entry.choices[key] === 'push' ? '写回' : '拉取')).join('、')}</span>
      <button type="button" className="ui-btn" onClick={() => { setRestoring(entry.target); select(entry.target) }}>重新比较</button>
      <button type="button" className="ui-btn ui-btn-ghost" onClick={() => discard(entry)}>移除选择</button>
    </div>)}
    {target && !missing && <ExchangeDialog key={pending?.name ?? target.import_id + '/' + target.number} project={project} target={target} select={select} saved={finish}
      pending={pending} remember={access ? remember : undefined} />}
  </>
}

/** 接收 value（字段集合）及 key（字段名），返回原样文本，无异常。空值显示清空含义，正文永不解析成 HTML。 */
function display(value: Fields, key: Key) {
  if (key === 'state') return { open: '开放', closed: '关闭', cancelled: '已取消' }[value.state]
  return (key === 'labels' ? value.labels.join('、') : value[key]) || '（空）'
}

/** 接收明确的议题目标、可选本机意图以及保存、关闭、成功回调，返回逐字段核对界面。
 * 修改选择、失败和重新读取都会清空验收与外部授权。断网时只允许保留方向，不排队写回。
 */
function ExchangeDialog({ project, target, select, saved, pending, remember }: Props & {
  target: IssueTarget; pending?: Entry; remember?: (choices: Choices) => Promise<void>
}) {
  const url = '/api/projects-hub/' + encodeURIComponent(project) + '/collab/issues/' + target.number + '/exchange'
  const [view, setView] = useState<Preview>()
  const [choices, setChoices] = useState<Choices>(pending?.choices ?? {})
  const [reload, setReload] = useState(0)
  const [error, setError] = useState('')
  const [accepted, setAccepted] = useState(false)
  const [confirmRemote, setConfirmRemote] = useState(false)
  const [busy, setBusy] = useState(false)
  const writing = useRef(false)
  const reading = useRef<AbortController | null>(null)
  const dirty = useRef(false)

  /** 无参数、无返回值或异常。失效时先取消读取，再撤销确认。写入已发出时保留方向，必须重读才能判断结果。 */
  function invalidate() {
    reading.current?.abort()
    setConfirmRemote(false)
    setAccepted(false)
    setView(undefined)
    setError(writing.current ? '操作结果尚未确认，请核对最新状态' : '页面、网络或账号已变化。可以先保存本机选择，稍后重新比较')
  }
  useResourceSuspension(invalidate)
  useSettingsChanged('git', invalidate)
  useLiveEvent(event => {
    // 保存本身也会发出项目刷新通知。写入中等待本次回执，不能将自己的变更当成其他窗口的修改。
    if (event.type === 'reset' || event.type === 'features.changed' ||
      (event.type === 'projects.changed' && !writing.current)) invalidate()
  })

  useLayoutEffect(() => {
    const ctl = new AbortController()
    reading.current = ctl
    if (document.hidden || !navigator.onLine) {
      invalidate()
      return
    }
    setError('')
    setView(undefined)
    setAccepted(false)
    setConfirmRemote(false)
    /** 无参数，返回重新核对的异步结果。只发送身份，不携带上次预览或确认，切换目标后丢弃旧结果。 */
    async function inspect() {
      try {
        const next = await api<Preview>(url, { method: 'POST', signal: ctl.signal, timeoutMs: 20000,
          body: JSON.stringify({ import_id: target.import_id }) })
        if (ctl.signal.aborted) return
        verifyIssuePreview(target, next)
        setView(next)
        if (!dirty.current && !pending) setChoices(next.local ? {} : { title: 'pull' })
      } catch (reason) {
        if (!ctl.signal.aborted) setError(reason instanceof Error ? reason.message : '无法核对来源，请检查访问权限')
      }
    }
    void inspect()
    return () => ctl.abort()
  }, [reload, target, url, pending])
  const pushes = keys.filter(key => choices[key] === 'push')
  const pulls = keys.filter(key => choices[key] === 'pull')
  const closing = choices.state === 'pull' && view?.remote.state === 'closed' && view.local?.state !== 'closed'
  const problem = pushes.length && pulls.length ? '拉取和写回请分两次确认。'
    : pushes.length && (!view?.writable || !view.local) ? '写回需要已有任务和已认证的平台账号。'
    : pushes.length > 1 && pushes.includes('labels') && view?.provider === 'gitea' ? 'Gitea 标签请单独写回。'
    : choices.state && view?.local?.state === 'cancelled' ? '取消任务不能映射议题状态，请跳过状态。'
    : closing && !view?.acceptance?.trim() ? '请跳过状态，先在任务中填写验收标准。'
    : !view?.local && choices.title !== 'pull' ? '新建任务需要拉取标题。' : ''
  const empty = !pushes.length && !pulls.length

  /** 接收 key（字段）和 dir（方向或跳过），返回空。重新选择后原有授权失效。 */
  function change(key: Key, dir: Direction | '') {
    const next = { ...choices }
    if (dir) next[key] = dir
    else delete next[key]
    dirty.current = true
    setChoices(next)
    setAccepted(false)
    setConfirmRemote(false)
  }
  /** 接收 offline（是否仅保存本机选择），返回异步执行结果。写入失败后废弃预览，禁止原样重发。 */
  async function apply(offline: boolean) {
    if (writing.current || empty) return
    // 其他窗口可能已移除选择，而存储通知尚在排队。提交前再次读取原值，不能凭弹窗内的副本写入平台。
    if (pending && !stillStored(pending)) {
      invalidate()
      setError('这份本机选择已被移除或替换，请关闭后重新选择')
      return
    }
    const session = reading.current
    if (!offline && (!session || session.signal.aborted || document.hidden || !navigator.onLine)) {
      invalidate()
      return
    }
    writing.current = true
    setBusy(true)
    try {
      if (offline) {
        await remember?.(choices)
        return
      }
      if (!view || problem || (closing && !accepted) || (pushes.length && !confirmRemote)) return
      const result = await api<{ task: Task; existed: boolean }>(url, { method: 'POST', signal: session?.signal, timeoutMs: 45000,
        body: JSON.stringify({ import_id: target.import_id, token: view.token, creating: !view.local,
          choices, accepted, confirm_remote: confirmRemote }) })
      // 窗口切换或断网不能撤销平台上已发送的操作。迟到回执不得消费离线选择或关闭另一个弹窗。
      if (session?.signal.aborted || session !== reading.current) return
      verifyIssueReceipt(project, view, choices, result)
      saved(result.task)
    } catch (reason) {
      // 主动中断等待时保留结果待核对提示，网络层的取消错误不能冒充平台拒绝。
      if (!offline && session?.signal.aborted) return
      setError(reason instanceof Error ? reason.message : '操作结果未知，请重新核对')
      if (!offline) setView(undefined)
    } finally {
      setAccepted(false)
      setConfirmRemote(false)
      setBusy(false)
      writing.current = false
    }
  }
  return <Dialog title={'核对议题 #' + target.number} onClose={() => { if (!writing.current) select() }}
    description={view?.local ? '已匹配任务 #' + view.task_number : view ? '未找到同源任务，确认后新建' : error ? '请重新核对议题身份' : '正在核对议题身份'}
    footer={<>
      <button type="button" className="ui-btn" disabled={busy} onClick={() => select()}>取消</button>
      {remember && !empty && <button type="button" className="ui-btn" disabled={busy} onClick={() => void apply(true)}>仅保存本机选择</button>}
      {view ? <button type="button" className="ui-btn ui-btn-primary" disabled={busy || empty || !!problem ||
        (!!closing && !accepted) || (!!pushes.length && !confirmRemote)} onClick={() => void apply(false)}>
        {busy ? '处理中…' : pushes.length ? '确认写回' : view.local ? '确认拉取' : '创建任务'}
      </button> : error && <button type="button" className="ui-btn" disabled={busy} onClick={() => setReload(n => n + 1)}>重新比较</button>}
    </>}>
    <div className="space-y-3 text-sm">
      {error && <Notice tone="error">{error}。不会自动重试，请重新核对两端内容。</Notice>}
      {pending && <p>已恢复本机方向。请核对最新内容，再决定是否提交。</p>}
      {!view && error && remember && <div className="space-y-2">
        <p>仅记录待核对的方向。恢复连接后需先读取最新内容。</p>
        {keys.map(key => <label key={key} className="flex items-center justify-between gap-2">
          {titles[key]}
          <select className="ui-select" value={choices[key] ?? ''} disabled={busy}
            onChange={event => change(key, event.target.value as Direction | '')}>
            <option value="">跳过</option>
            <option value="pull">平台 → 本地</option>
            <option value="push">本地 → 平台</option>
          </select>
        </label>)}
      </div>}
      {view && <>
        <p className="break-all text-xs text-muted">{view.provider} · {view.account || '当前连接'} · {view.url}</p>
        {!view.local && !!target.candidate && <Notice tone="error">任务 #{target.candidate} 含旧来源链接，仅供参考。继续会新建独立任务。</Notice>}
        <p>未选择的字段保持原样。标签会整组替换，开放对应待办或进行中，重新开放会回到待办。</p>
        {keys.map(key => <div className="space-y-2 rounded-lg border border-line p-3" key={key}>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <strong>{titles[key]} · {view.changes ? changes[view.changes[key]] : '新建'}</strong>
            <select aria-label={titles[key] + '更新方向'} className="ui-select" disabled={busy}
              value={choices[key] ?? ''} onChange={event => change(key, event.target.value as Direction | '')}>
              <option value="">跳过</option>
              <option value="pull">{view.changes?.[key] === 'same' ? '记录共同版本' : '平台 → 本地'}</option>
              {(view.local || choices[key] === 'push') && <option disabled={!view.writable || !view.local} value="push">本地 → 平台</option>}
            </select>
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            {view.local && <div className="min-w-0"><div className="text-xs text-muted">本地</div>
              <div className="max-h-40 overflow-auto whitespace-pre-wrap break-words">{display(view.local, key)}</div></div>}
            <div className="min-w-0"><div className="text-xs text-muted">平台</div>
              <div className="max-h-40 overflow-auto whitespace-pre-wrap break-words">{display(view.remote, key)}</div></div>
          </div>
        </div>)}
        {problem && <Notice tone="error">{problem}</Notice>}
        {!problem && closing && <label className="block"><input type="checkbox" checked={accepted} disabled={busy}
          onChange={event => setAccepted(event.target.checked)} /> 确认已通过验收并完成任务 · {view.acceptance}</label>}
        {!problem && !!pushes.length && <label className="block"><input type="checkbox" checked={confirmRemote} disabled={busy}
          onChange={event => setConfirmRemote(event.target.checked)} /> 确认向平台提交所选本地内容，覆盖议题的{pushes.map(key => titles[key]).join('、')}</label>}
      </>}
    </div>
  </Dialog>
}
