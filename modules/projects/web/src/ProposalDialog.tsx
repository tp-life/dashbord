/** 新建同仓库 PR/MR。未确认时支持本机加密保存，平台草稿与本机草稿必须分别由用户发起。 */
import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { matchesProposalPreview, matchesReviewReceipt } from './reviewNavigation'
import { useExecutionScope } from './useExecutionScope'
import { useResourceWindow } from './useResourceVisibility'
import { api, Dialog, Field, Notice } from './runtime'
import { collabApi, type HubProject, type PlatformCapabilities, type ProposalInput, type ReviewPreview, type ReviewReceipt } from './api'
import { draftAccess, type DraftAccess } from './taskDraftVault'
import { loadProposalDrafts, removeProposalDraft, saveProposalDraft, type ProposalDraft, type ProposalText } from './proposalDrafts'

type Props = {
  project: HubProject
  binding: string
  branch: string
  initial: PlatformCapabilities
  caps: PlatformCapabilities | null
  dismiss: () => void
  done: (message: string) => void
}

/** 接收 project（项目）、binding（账号绑定轮次字符串）、branch（当前分支）、initial（打开时来源）、caps（最新能力）、dismiss 和 done（退出与完成回调）。
 * 返回建单窗口。远端拒绝或草稿保存失败保留输入，来源变化禁止沿用原批准。
 */
export function ProposalDialog({ project, binding, branch, initial, caps, dismiss, done }: Props) {
  const source = initial.review_source!
  const { visibility, isCurrent } = useResourceWindow()
  const writable = !!visibility && !!source && caps?.review_source === source && !!caps?.review_create && !project.archived
  const bound = useExecutionScope(binding, true)
  const scope = JSON.stringify([binding, project.updated_at, source, visibility])
  const active = useExecutionScope(scope, writable)
  const label = initial.provider === 'gitlab' ? 'MR' : 'PR'
  const [text, setText] = useState<ProposalText>({
    title: '', body: '', draft: false, source_branch: branch === project.default_branch ? '' : branch, target_branch: project.default_branch || '',
  })
  const [access, setAccess] = useState<DraftAccess>()
  const [drafts, setDrafts] = useState<ProposalDraft[]>([])
  const [selected, setSelected] = useState<ProposalDraft>()
  const [warning, setWarning] = useState('')
  const [branches, setBranches] = useState<string[]>([])
  const [page, setPage] = useState(1)
  const [more, setMore] = useState(false)
  const [branchError, setBranchError] = useState(false)
  const [busy, setBusy] = useState(false)
  const [discard, setDiscard] = useState(false)
  const [dirty, setDirty] = useState(false)
  const [error, setError] = useState('')
  const [plan, setPlan] = useState<{ input: ProposalInput; preview: ReviewPreview }>()
  // 勾选只属于本次预览。双击或长按原来的预览按钮不能直接把本机草稿提交到平台。
  const [approved, setApproved] = useState<ReviewPreview>()
  const [receipt, setReceipt] = useState<ReviewReceipt>()
  const lock = useRef(false)
  const list = useId()
  const ready = writable && !!text.title.trim() && !!text.source_branch && !!text.target_branch &&
    text.source_branch !== text.target_branch && (!text.draft || !!caps?.review_draft)

  // 账号或可见周期改变后只能沿用手写的草稿。已发送的创建保留原票据，不允许重新发起建单。
  useLayoutEffect(() => {
    setBranches([])
    setPage(1)
    setMore(false)
    setBranchError(false)
  }, [scope, writable])
  useLayoutEffect(() => {
    setApproved(undefined)
    setPlan(undefined)
  }, [scope, writable, receipt])

  // 本机密钥和分支提示独立加载。平台不可用时仍可恢复原稿，反之亦然。
  useEffect(() => {
    const ctl = new AbortController()
    /** 无参加载本机加密草稿，返回 Promise<void>。关闭窗口后忽略迟到结果，解密失败不清空存储。 */
    async function restore() {
      try {
        const key = await draftAccess(await api<{ scope: string; key: string }>('/api/projects-hub/drafts/v1',
          { signal: ctl.signal, cache: 'no-store', timeoutMs: 5000 }))
        const saved = await loadProposalDrafts(key, source)
        if (ctl.signal.aborted) return
        setAccess(key)
        setDrafts(saved.entries)
        if (saved.unreadable) setWarning('部分草稿无法读取，已保留原记录。')
      } catch {
        if (!ctl.signal.aborted) setWarning('本机草稿不可用，请在退出前复制原文。')
      }
    }
    void restore()
    return () => ctl.abort()
  }, [source])

  useEffect(() => {
    // 等待回执时没有可编辑的分支。切回前台或切换账号均不应自动请求另一份候选清单。
    if (!writable || receipt) return
    const ctl = new AbortController()
    setMore(false)
    setBranchError(false)
    /** 无参读取当前页，返回 Promise<void>。列表只作名称提示，错误不阻止输入精确分支名。 */
    async function suggest() {
      try {
        const result = await collabApi.reviewBranches(project.id, source, page, ctl.signal)
        if (ctl.signal.aborted || !active() || !isCurrent()) return
        setBranches(old => [...new Set([...old, ...result.branches])])
        setMore(result.more)
      } catch {
        if (!ctl.signal.aborted) setBranchError(true)
      }
    }
    void suggest()
    return () => ctl.abort()
  }, [project.id, source, page, writable, scope, receipt])

  /** 以 patch（变更字段）更新草稿，无返回值。任意改动后必须从头预览，不能沿用之前的外发确认。 */
  function change(patch: Partial<ProposalText>) {
    setText({ ...text, ...patch })
    setDirty(true)
    setError('')
    setDiscard(false)
    setPlan(undefined)
  }

  /** 无参请求关闭，无返回值。提交途中或结果不确定时阻止误关，未保存时先提示。 */
  function close() {
    if (lock.current || receipt) return
    if (dirty) setDiscard(true)
    else dismiss()
  }

  /** 接收 item（本机选中的密文），显式删除，无返回值。存储不可写时保留恢复入口。 */
  function remove(item: ProposalDraft) {
    try {
      removeProposalDraft(item)
      setDrafts(old => old.filter(entry => entry.name !== item.name))
      if (selected === item) {
        setSelected(undefined)
        setDirty(true)
      }
    } catch { setError('删除本机草稿失败') }
  }

  /** 接收 step（本机保存、预览、确认或回执查询），返回 Promise<void>。
   * 首次异步调用前互斥。只发送冻结的预览原文，发生断线后不得把查询重定向为再次建单。
   */
  async function submit(step: 'save' | 'preview' | 'confirm' | 'receipt') {
    const ticket = step === 'receipt' ? receipt?.ticket : plan?.preview.ticket
    if (step === 'confirm' && (!plan || approved !== plan.preview || discard)) return
    if (step === 'receipt' && (!receipt || !isCurrent())) return
    if (lock.current || (step === 'confirm' || step === 'preview') && (!ready || receipt || !active() || !isCurrent())) return
    lock.current = true
    setBusy(true)
    setError('')
    try {
      if (step === 'save') {
        if (!access) return
        const entry = await saveProposalDraft(access, source, text)
        setDrafts(old => [entry, ...old])
        setSelected(entry)
        setDirty(false)
        setDiscard(false)
        return
      }
      if (step === 'preview') {
        const { body, ...proposal } = text
        const input: ProposalInput = { action: 'create', source_key: source, proposal, body }
        const preview = await collabApi.previewProposal(project.id, input)
        if (!active() || !isCurrent()) return
        if (!matchesProposalPreview(project.id, input, preview) || preview.repo !== initial.repo_path || preview.provider !== initial.provider) {
          throw new Error('平台预览与建单选择不一致，请重新核对仓库和分支')
        }
        setApproved(undefined)
        setPlan({ input, preview })
        return
      }
      if (!ticket) return
      let result: ReviewReceipt
      if (step === 'receipt') {
        result = await collabApi.proposalReceipt(project.id, ticket)
      } else {
        if (!plan) return
        // 账号和分支预览仅供提交前核对。查询与草稿清理使用原票据和本机所选版本，不能恢复旧确认。
        setReceipt({ ticket, outcome: 'running', message: '正在核对建单结果，请勿重复创建。' })
        setPlan(undefined)
        result = await collabApi.confirmProposal(project.id, plan.input, ticket)
      }
      // 账号已变时，即使票据匹配也不能自动清除原账号保存的草稿。保留原票据供用户重新查询。
      if (!bound() || !isCurrent() || !matchesReviewReceipt(ticket, result)) throw new Error('回执与当前窗口不符，请查询原操作')
      if (result.outcome === 'done') {
        // 只有原文完整匹配的已提交版本才可清理，其他窗口和此前保存的独立版本继续保留。
        let note = ''
        if (selected && !dirty) {
          try { removeProposalDraft(selected) } catch { note = '，本机草稿未清理' }
        }
        done(result.message + note)
      } else if (result.outcome === 'rejected') {
        setError(result.message)
        setPlan(undefined)
        setReceipt(undefined)
      } else setReceipt(result)
    } catch (cause) {
      if (step === 'preview' && (!active() || !isCurrent())) return
      if (step === 'confirm' || step === 'receipt') setReceipt({ ticket, outcome: 'unknown', message: '结果不明，请查询原回执或在平台核对，勿重复创建。' })
      setError(cause instanceof Error ? cause.message : '操作未完成，请保留原文')
    } finally {
      lock.current = false
      setBusy(false)
    }
  }

  const pr = plan?.preview
  return (
    <Dialog title={'新建 ' + label} description={initial.provider_label + ' · ' + initial.repo_path} onClose={close}
      footer={<>
        {receipt ? <>
          <button className="ui-btn" disabled={busy || receipt.outcome === 'running'} onClick={dismiss}>已在平台核对，退出</button>
          <button className="ui-btn ui-btn-primary min-h-11" disabled={busy || !visibility} onClick={() => void submit('receipt')}>查询回执</button>
        </> : discard ? <>
          <button className="ui-btn" onClick={() => setDiscard(false)}>继续编辑</button>
          <button className="ui-btn text-tone-error" onClick={dismiss}>放弃未保存的修改</button>
        </> : <>
          <button className="ui-btn" disabled={busy} onClick={() => pr ? setPlan(undefined) : close()}>{pr ? '返回修改' : '取消'}</button>
          {!pr && <button className="ui-btn" disabled={!access || !dirty || busy} onClick={() => void submit('save')}>存为本机草稿</button>}
          <button type="button" key={pr ? 'confirm' : 'preview'} className="ui-btn ui-btn-primary min-h-11" disabled={busy || !ready || (!!pr && approved !== pr)} onClick={() => void submit(pr ? 'confirm' : 'preview')}>
            {busy ? '处理中…' : pr ? pr.draft ? '确认创建远端草稿' : '确认创建 ' + label : '核对并预览'}
          </button>
        </>}
      </>}>
      <div className="min-w-0 space-y-3 text-[13px] [overflow-wrap:anywhere]">
        {initial.web_url && <a className="underline" target="_blank" rel="noreferrer" href={initial.web_url}>打开平台仓库 ↗</a>}
        {!receipt && !writable && <Notice tone="warn">来源已变化或当前无法建单。可保存本机草稿，再核对仓库和账号。</Notice>}
        {receipt ? <p>已提交确认。查询只读取原回执，不会再次建单。</p> : pr ? <>
          <div className="space-y-1 break-all rounded border p-3">
            <div>{pr.account}（@{pr.login}）· {pr.instance} · {pr.repo}</div>
            <div>来源 {pr.source_branch} <code>{pr.head_sha}</code></div>
            <div>目标 {pr.target_branch} <code>{pr.base_sha}</code></div>
            <strong className="block">{pr.draft ? '远端草稿' : '正式 ' + label} · {pr.title}</strong>
            <pre className="max-h-48 overflow-auto whitespace-pre-wrap">{plan?.input.body || '（正文为空）'}</pre>
          </div>
          <label className="flex min-h-11 items-center gap-2">
            <input type="checkbox" disabled={busy || !ready} checked={approved === pr}
              onChange={event => setApproved(event.target.checked ? pr : undefined)} />
            已核对账号、仓库、分支和正文，准备创建{pr.draft ? '远端草稿' : label}
          </label>
          <p className="text-muted">确认时再次核对两个分支。平台按分支创建，期间有新推送时请核对实际版本。</p>
        </> : <>
          {drafts.length > 0 && <details>
            <summary>本机草稿（{drafts.length}）{selected && !dirty ? ' · 当前内容已保存' : ''}</summary>
            <div className="max-h-32 overflow-auto">
              {drafts.map(item => <div key={item.name} className="flex items-center gap-2">
                <button className="flex-1 truncate text-left underline" disabled={busy || dirty}
                  onClick={() => { setSelected(item); setText(item.text); setError('') }}>
                  {item.text.title || '未命名'} · {new Date(item.saved).toLocaleString()}
                </button>
                <button className="ui-btn ui-btn-ghost" disabled={busy} onClick={() => remove(item)}>删除</button>
              </div>)}
            </div>
          </details>}
          <div className="grid grid-cols-2 gap-2">
            <Field label="源分支"><input className="ui-input" list={list} value={text.source_branch} disabled={busy}
              onChange={e => change({ source_branch: e.target.value })} placeholder="已推送的分支" /></Field>
            <Field label="目标分支"><input className="ui-input" list={list} value={text.target_branch} disabled={busy}
              onChange={e => change({ target_branch: e.target.value })} placeholder="合入分支" /></Field>
          </div>
          <datalist id={list}>{branches.map(name => <option key={name} value={name} />)}</datalist>
          {more && <button className="underline" onClick={() => setPage(page + 1)}>加载更多分支</button>}
          {branchError && <p className="text-muted">未能获取分支列表，可直接填写远端分支名。</p>}
          <Field label="标题"><input className="ui-input" disabled={busy} value={text.title} onChange={e => change({ title: e.target.value })} /></Field>
          <Field label="正文"><textarea className="ui-input min-h-32 w-full" disabled={busy} value={text.body} onChange={e => change({ body: e.target.value })} /></Field>
          {caps?.review_draft || text.draft ? <label className="flex items-center gap-2">
            <input type="checkbox" checked={text.draft} disabled={busy} onChange={e => change({ draft: e.target.checked })} />
            在平台创建远端草稿
          </label> : <p className="text-muted">当前无法保证远端草稿状态，可保存在本机或到平台创建。</p>}
          <p className="text-muted">本机草稿仅在此浏览器加密保存，恢复后仍须手动确认。</p>
        </>}
        {receipt && <Notice tone="warn">{receipt.message}</Notice>}
        {warning && <Notice tone="warn">{warning}</Notice>}
        {error && <Notice tone="error">{error}</Notice>}
      </div>
    </Dialog>
  )
}
