/** 平台评审编辑器。页面内保留未发评论和不确定回执，禁止将正文、票据或账号写入浏览器持久存储。 */
import { useLayoutEffect, useRef, useState } from 'react'
import { useExecutionScope } from './useExecutionScope'
import { useResourceWindow } from './useResourceVisibility'
import { matchesReviewPreview, matchesReviewReceipt } from './reviewNavigation'
import { CurrentReviewRules, ReviewLines, ReviewRules } from './ReviewContext'
import { Dialog, Notice } from './runtime'
import { collabApi, type RemotePR, type ReviewAction, type ReviewAnchor, type ReviewIntent, type ReviewPreview, type ReviewReceipt } from './api'

const labels: Record<ReviewAction, string> = { comment: '发表评论', inline: '行内评论', approve: '批准', merge: '合并', close: '关闭请求' }
type Props = {
  project: string
  binding: string
  target: RemotePR
  latest?: RemotePR
  actions: ReviewAction[]
  showPolicy: boolean
  dismiss: () => void
  refresh: () => void
  done: (message: string) => void
}
type Confirmation = { preview: ReviewPreview; intent: ReviewIntent }

/** 按项目 project、账号绑定轮次 binding（字符串）、已选请求 target、列表快照 latest 和平台能力 actions 渲染操作窗口，返回 React 元素。
 * showPolicy 指示是否展示平台规则，dismiss、refresh、done 分别用于关闭、刷新和完成通知。读取失败保留原文，确认断线后禁止自动重发。
 */
export function ReviewActions({ project, binding, target, latest, actions, showPolicy, dismiss, refresh, done }: Props) {
  const [subject, setSubject] = useState(target)
  const [anchor, setAnchor] = useState<ReviewAnchor>()
  // 选行和已加载页面的核对结果分开保存。退出预览后，只有重读的页面仍含原坐标才允许再次预览。
  const [verified, setVerified] = useState<ReviewAnchor>()
  const [previous, setPrevious] = useState<ReviewAnchor>()
  const [revision, setRevision] = useState(0)
  const [discard, setDiscard] = useState(false)
  const [action, setAction] = useState<ReviewAction>('comment')
  const [body, setBody] = useState('')
  const [plan, setPlan] = useState<Confirmation>()
  // 手机双击或键盘长按可能连续命中原地替换的页脚。只认可用户在本次预览末尾勾选过的对象。
  const [acknowledged, setAcknowledged] = useState<Confirmation>()
  const [receipt, setReceipt] = useState<ReviewReceipt>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const lock = useRef(false)
  const pr = plan?.preview
  const pending = !!receipt && receipt.outcome !== 'rejected'
  const replaced = !!latest && (latest.number !== subject.number || latest.source_key !== subject.source_key || latest.object_id !== subject.object_id)
  const changed = !!latest && (replaced || latest.title !== subject.title || latest.head_sha !== subject.head_sha || latest.target_branch !== subject.target_branch ||
    latest.source_branch !== subject.source_branch || latest.state !== subject.state || latest.draft !== subject.draft)
  const commenting = action === 'comment' || action === 'inline'
  const needsCheck = !!plan && acknowledged !== plan
  const missing = (commenting && !body.trim()) || (action === 'inline' && (!anchor || (!pr && verified !== anchor)))
  const { visibility, isCurrent } = useResourceWindow()
  const supported = !!latest && actions.includes(action) && subject.state === 'open' && !!subject.head_sha && !!subject.source_key && !!subject.object_id
  const readable = !!visibility && supported && !changed
  const bound = useExecutionScope(binding, true)
  const active = useExecutionScope(JSON.stringify([binding, subject.source_key, subject.object_id, visibility]), readable)
  // 刷新、撤权或切网立即清除未发送的票据及坐标。已发出的写入仍要保留原票据，只能查询，防止未知结果被误重发。
  useLayoutEffect(() => {
    setAcknowledged(undefined)
    setPlan(undefined)
    setAnchor(undefined)
    setVerified(undefined)
  }, [binding, readable, visibility, pending])

  /** 按 next（用户点选的坐标，空值表示过期）变更定位，无返回值。旧行只用于高亮，不能复用其批准。 */
  function locate(next?: ReviewAnchor) {
    if (lock.current || (next && next === anchor)) return
    if (!next && anchor) setPrevious(anchor)
    setVerified(undefined)
    setAnchor(next)
    setPlan(undefined)
    setError('')
  }

  /** 无参刷新列表及评审上下文，无返回值。仅在可编辑时触发，失效后必须重新选择行及预览。 */
  function reload() {
    if (lock.current || pending) return
    locate(undefined)
    setRevision(value => value + 1)
    refresh()
  }

  /** 无参关闭请求，无返回值。误触遮罩和退出键时不能静默丢弃未提交的文字或未核对的回执。 */
  function close() {
    if (lock.current || pending) return
    if (body) {
      setDiscard(true)
      return
    }
    dismiss()
  }

  /** 传入 next（更新的同一对象，可选），清除旧确认且保留草稿，无返回值。版本变化时要求重新选择审批动作。 */
  function edit(next?: RemotePR) {
    if (lock.current) return
    setAcknowledged(undefined)
    setError('')
    setDiscard(false)
    setReceipt(undefined)
    setPlan(undefined)
    if (anchor) setPrevious(anchor)
    if (next) {
      locate(undefined)
      setSubject(next)
      if (action !== 'inline') setAction('comment')
    }
  }

  /** 接收 step（预览、确认或只读查询），返回 Promise<void>。本地互斥在首个异步调用前生效。
   * 请求失败保留正文。提交一旦发出，只能查询原批准，直至得到终态或用户亲自到平台核实。
   */
  async function submit(step: 'preview' | 'confirm' | 'receipt') {
    const ticket = step === 'receipt' ? receipt?.ticket : plan?.preview.ticket
    if (step === 'confirm' && (!plan || needsCheck || discard)) return
    if (step === 'receipt' && (!pending || !isCurrent())) return
    if (lock.current || (step !== 'receipt' && (!active() || !isCurrent() || pending || missing))) return
    lock.current = true
    setBusy(true)
    setError('')
    try {
      if (step === 'preview') {
        setAcknowledged(undefined)
        const intent: ReviewIntent = {
          source_key: subject.source_key!, object_id: subject.object_id!, head_sha: subject.head_sha!,
          action, body: commenting ? body : '', anchor: action === 'inline' ? anchor : undefined,
        }
        const preview = await collabApi.previewReview(project, subject.number, intent)
        if (!active() || !isCurrent()) return
        if (!matchesReviewPreview(project, subject, intent, preview)) throw new Error('预览与当前评审不一致，请刷新列表后重新核对')
        setPlan({ preview, intent })
        return
      }
      if (!ticket) return
      let result: ReviewReceipt
      if (step === 'receipt') {
        result = await collabApi.reviewReceipt(project, subject.number, ticket)
      } else {
        if (!plan) return
        // 外发后查询只需要原票据。立即撤下账号、差异行及规则，避免换账号后列表重新可用时展示旧内容。
        setReceipt({ ticket, outcome: 'running', message: '正在确认平台结果，请勿重复提交。' })
        setPlan(undefined)
        result = await collabApi.confirmReview(project, subject.number, plan.intent, ticket)
      }
      // 切换账号后旧响应不能关闭窗口。用户主动查询时使用当时的授权轮次与原票据，不会再次提交评审。
      if (!bound() || !isCurrent() || !matchesReviewReceipt(ticket, result)) throw new Error('回执与当前窗口不符，请查询原操作')
      if (result.outcome === 'done') {
        done(labels[action] + '成功 · #' + subject.number)
      } else if (result.outcome === 'rejected') {
        if (anchor) {
          setPrevious(anchor)
          setAnchor(undefined)
          setRevision(value => value + 1)
        }
        setError(result.message)
        setPlan(undefined)
        setReceipt(undefined)
        refresh()
      } else {
        setReceipt(result)
      }
    } catch (cause) {
      if (step === 'preview' && (!active() || !isCurrent())) return
      // 即使源提交未变，目标分支或差异版本也可能已经变化。旧位置只可用于提示候选。
      if (step === 'preview' && anchor) {
        setPrevious(anchor)
        setAnchor(undefined)
        setRevision(value => value + 1)
      }
      if (step !== 'preview') setReceipt({ ticket, outcome: 'unknown', message: '未收到确定回执，请查询或在平台核对，请勿重发。' })
      setError(cause instanceof Error ? cause.message : '请求失败，草稿已保留')
    } finally {
      setBusy(false)
      lock.current = false
    }
  }

  return (
    <Dialog
      title={'评审 #' + subject.number}
      description={pending ? labels[action] + ' · 核对平台结果' : pr?.title || subject.title}
      onClose={close}
      footer={<>
        {discard ? <>
          <button type="button" className="ui-btn" onClick={() => setDiscard(false)}>继续编辑</button>
          <button type="button" className="ui-btn text-tone-error" onClick={dismiss}>确认放弃草稿</button>
        </> : pending ? <>
          <button type="button" className="ui-btn" disabled={busy || receipt?.outcome === 'running'} onClick={dismiss}>已在平台核对，退出</button>
          <button type="button" className="ui-btn ui-btn-primary min-h-11" disabled={busy || !visibility} onClick={() => void submit('receipt')}>查询回执</button>
        </> : <>
          <button type="button" className="ui-btn" disabled={busy} onClick={() => pr ? edit() : close()}>{pr ? '返回修改' : body ? '放弃草稿' : '取消'}</button>
          <button type="button" key={pr ? 'confirm' : 'preview'} className="ui-btn ui-btn-primary min-h-11"
            disabled={busy || !readable || missing || needsCheck}
            onClick={() => void submit(pr ? 'confirm' : 'preview')}>
            {busy ? '处理中…' : pr ? '确认' + labels[action] : '核对并预览'}
          </button>
        </>}
      </>}
    >
      <div className="min-w-0 space-y-3 break-words text-[13px] [overflow-wrap:anywhere]">
        <div className="flex flex-wrap items-center gap-3">
          {subject.web_url && <a href={subject.web_url} target="_blank" rel="noreferrer" className="underline">在平台核对 #{subject.number} ↗</a>}
          {!pending && <button type="button" className="ui-btn ui-btn-ghost" disabled={busy} onClick={reload}>刷新列表</button>}
        </div>
        {changed && latest && !pending && <Notice tone="warn">
          已过期。原提交 {subject.head_sha?.slice(0, 12)}，当前 {latest.head_sha?.slice(0, 12)} · {latest.source_branch} → {latest.target_branch}。
          {replaced ? <p>请求来源或标识已变化。请复制未发评论，返回列表重新选择。</p> :
            latest.state === 'open' && <button type="button" disabled={busy} className="underline" onClick={() => edit(latest)}>保留评论并重新核对</button>}
        </Notice>}
        {pending ? <p>已提交确认。查询只读取原回执，不会再次发送评审。</p> : pr ? <>
          <div className="space-y-1 rounded border p-3">
            <div>{pr.provider} · {pr.account}（@{pr.login}）</div>
            <div className="break-all">{pr.instance} · {pr.repo} #{subject.number}</div>
            <div>来源 {pr.source_branch} <code className="break-all">{pr.head_sha}</code></div>
            <div>目标 {pr.target_branch} <code className="break-all">{pr.base_sha}</code></div>
            <strong className="block">{labels[action]}{pr.draft && ' · 草稿'}</strong>
            {pr.line?.anchor && <div>
              <p className="break-all">{pr.line.anchor.path} · {pr.line.anchor.side === 'LEFT' ? '旧' : '新'}第 {pr.line.anchor.line} 行</p>
              <pre className="max-h-48 overflow-auto whitespace-pre-wrap break-all">{pr.line.kind}{pr.line.text}</pre>
              {pr.line.no_lf && <p className="text-tone-warn">文件末尾无换行</p>}
            </div>}
            {plan?.intent.body && <pre className="max-h-48 overflow-auto whitespace-pre-wrap break-words">{plan.intent.body}</pre>}
          </div>
          {pr.policy && <ReviewRules policy={pr.policy} />}
          {action === 'merge' && <Notice tone="warn">确认后立即请求平台合并到 {pr.target_branch}，不强制跳过检查。</Notice>}
          <label className="flex min-h-11 items-center gap-2">
            <input type="checkbox" checked={!needsCheck} disabled={!readable || busy}
              onChange={event => setAcknowledged(event.target.checked ? plan : undefined)} />
            已核对账号、提交和目标分支，准备{labels[action]} #{subject.number}
          </label>
          {(action === 'close' || action === 'comment') && <p className="text-muted">此操作作用于整个请求。提交前会再次读取版本，平台写入期间仍可能有新的推送。</p>}
        </> : <>
          {showPolicy && readable && <CurrentReviewRules key={revision + ':' + visibility} project={project} subject={subject} />}
          <div>{subject.source_branch} → {subject.target_branch} · <code>{subject.head_sha?.slice(0, 12)}</code></div>
          <div className="flex flex-wrap gap-2">
            {actions.map(key => <button type="button" key={key} aria-pressed={action === key}
              className={'ui-btn min-h-11' + (action === key ? ' ui-btn-primary' : '')}
              disabled={busy || (key !== 'comment' && key !== 'inline' && !!body) || (subject.draft && (key === 'merge' || key === 'approve'))}
              onClick={() => { if (action !== key) locate(undefined); setAction(key) }}>{labels[key]}</button>)}
          </div>
          {action === 'inline' && readable && <ReviewLines key={revision + ':' + visibility + ':' + subject.head_sha}
            project={project} subject={subject} previous={previous} selected={anchor} disabled={busy} select={locate} verified={setVerified} />}
          {commenting && <>
            <textarea className="ui-input min-h-32 w-full max-w-full text-base sm:text-[13px]" aria-label="评论正文" value={body} disabled={busy}
              onChange={event => setBody(event.target.value)} placeholder="写下对这次变更的意见…" />
            <p className="text-muted">草稿仅保留在当前窗口。请先处理评论，再批准、合并或关闭。</p>
          </>}
        </>}
        {!supported && !pending && <Notice tone="warn">{!latest ? '当前列表尚未核对到原请求，请刷新列表或在平台处理。' : '缺少平台能力、凭据或提交版本，请在平台处理。'}</Notice>}
        {discard && <Notice tone="warn">退出会丢失未发送的评论。</Notice>}
        {receipt && <Notice tone="warn">{receipt.message}</Notice>}
        {error && <Notice tone="error">{error}</Notice>}
      </div>
    </Dialog>
  )
}
