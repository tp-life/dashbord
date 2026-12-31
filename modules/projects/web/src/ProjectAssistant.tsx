/** 项目和任务共用单次授权入口。会话只在当前窗口内显示，不写入草稿、浏览器存储、同步或备份。 */
import { useEffect, useRef, useState } from 'react'
import { useResourceSuspension } from './useResourceVisibility'
import { matchesAnswer, matchesSession, matchesStop, type Answer, type AssistantSession, type Evidence, type Kind, type Source } from './assistantSession'
import { citationLines } from './assistantCitations'
import { AIReviewButton, type AIApproval } from './AIReview'
import { useHiddenFeatures } from './ProjectDisplaySettings'
import { AssistantCode, selectedCode, type CodeDraft } from './AssistantCode'
import { AssistantMaterials, type Material } from './AssistantMaterials'
import { api, Dialog, Notice, openLink, useFeatures, useLiveEvent } from './runtime'

/** 范围只接受稳定标识，任务编辑器中尚未保存的输入不能自动进入模型。 */
type Scope = { project: string; task?: string }
/** 回执仅展示动作和授权种类，始终不带资料内容。 */
type Dispatch = { action: string; level?: 'L1' | 'L2'; kinds?: Kind[]; files?: number; at: string; success: boolean }
const actions: Record<string, string> = {
  stop: '撤销本机确认', 'handoff-draft': '交接草稿', 'handoff-preview': '交接预览', 'handoff-export': '简报导出复核', 'handoff-report': '回报核对',
  'handoff-patch': '交接差异核对', 'handoff-selection': '交接提交复核',
  ask: '问答', 'report-polish': '复盘润色', 'commit-message': '提交说明', diagnose: '诊断', 'decompose-plan': '任务拆解', summary: '进展摘要' }
type Context = { session: AssistantSession; recent?: Dispatch[]; name: string; task_title?: string; has_note: boolean; configured: boolean; policy: string; updated_at: string }
type Turn = Answer & { question: string }
const labels = { project: '项目简介', task: '任务标题、状态与说明', note: '项目资料', commit: '本机提交摘要', readme: 'README.md 摘录', code: '源码选段', diff: '提交差异' }

/**
 * 接收 scope（项目和可选任务标识），返回独立会话入口或隐藏状态，无异常。
 * 切换实体直接卸载旧会话，即使两个项目恰好具有同一任务编号也不重用任何状态。
 */
export function ProjectAssistant(scope: Scope) {
  const hidden = useHiddenFeatures()
  const notes = useFeatures().enabled('notes')
  if (hidden.has('assist')) return null
  return <AssistantLauncher key={JSON.stringify([scope.project, scope.task, notes])} {...scope} />
}

/** 接收 scope（当前项目与任务），返回仅对该范围生效的打开按钮。切换范围时连同打开状态一起释放，无异常。 */
function AssistantLauncher(scope: Scope) {
  const [open, setOpen] = useState(false)
  return <>
    <button type="button" className="ui-btn" onClick={() => setOpen(true)}>{scope.task ? '询问这项任务' : '项目助手'}</button>
    {open && <Session {...scope} close={() => setOpen(false)} />}
  </>
}

/**
 * 接收项目和任务标识（string）及关闭回调，返回会话框。加载、权限及模型错误显示在当前窗口，无自动重试。
 * 资料变更时清空展示并中止旧请求，等待用户重新读取，避免旧回复覆盖新的来源列表。
 */
function Session({ project, task, close }: Scope & { close: () => void }) {
  const root = '/api/projects-hub/' + encodeURIComponent(project) + '/ai'
  const [view, setView] = useState<Context>()
  const [revision, setRevision] = useState(0)
  const [question, setQuestion] = useState('')
  const notes = useFeatures().enabled('notes')
  const [pages, setPages] = useState<Material[]>([])
  const [readme, setReadme] = useState<{ from: string; to: string }>()
  const [commits, setCommits] = useState<Material[]>([])
  const [code, setCode] = useState<CodeDraft>()
  const [chosen, setChosen] = useState<('project' | 'task' | 'note')[]>([])
  const [turns, setTurns] = useState<Turn[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [confirmPolicy, setConfirmPolicy] = useState(false)
  const [state, setState] = useState<'ready' | 'paused' | 'stopping' | 'stopped' | 'unknown'>('ready')
  const revoking = useRef(false)
  const pending = useRef<AbortController | null>(null)

  /** 接收 items（本轮已选提交），无返回值或异常。任何提交选择变化都撤回文件授权，不能把旧范围带到另一组提交。 */
  function selectCommits(items: Material[]) {
    setCode(undefined)
    setCommits(items)
  }

  /** 无参作废会话，不返回值或抛错。先取消再移除预览，所有异步结果都要核对自己的取消信号。 */
  function reset() {
    pending.current?.abort()
    pending.current = null
    setBusy(false)
    setView(undefined)
    setQuestion('')
    setChosen([])
    setPages([])
    selectCommits([])
    setReadme(undefined)
    setTurns([])
    setConfirmPolicy(false)
    setError('')
    setRevision(n => n + 1)
  }

  /** 无参数、无返回值或异常。停止通知和请求失败可能先后到达，均应清空资料并等待本人重读。
   * 单独调用 reset 会更新 revision 并在 ready 状态发起查询，可能在另一个窗口停止项目后再次探测主笔记。 */
  function pause() {
    reset()
    setState(previous => previous === 'ready' ? 'paused' : previous)
  }

  // 浏览器恢复时可能缺少撤权事件。丢弃引用和候选，不能自动重放问题或覆盖停止回执。
  useResourceSuspension(pause)

  /** 处理宿主事件对象，无返回值和异常。笔记或项目权限变更时不保留可能受保护的历史片段。 */
  useLiveEvent(event => {
    if (!['projects.changed', 'notes.changed', 'reset', 'features.changed'].includes(event.type)) return
    // 其他窗口停止项目与普通项目修改共用刷新通知。清空后等本人确认再读，避免停止本身引发新的笔记查询。
    pause()
  })

  /** 按当前标识获取候选。无参，返回卸载清理函数。网络失败只保留重试入口，禁止复用旧权限。 */
  useEffect(() => {
    if (state !== 'ready' || document.hidden || revoking.current) return
    const ctrl = new AbortController()
    pending.current = ctrl
    const suffix = task ? '?task_id=' + encodeURIComponent(task) : ''
    api<Context>(root + '/context' + suffix, { signal: ctrl.signal, cache: 'no-store' }).then(data => {
      if (ctrl.signal.aborted || pending.current !== ctrl) return
      if (!matchesSession(data?.session, project, task)) throw new Error('项目或任务范围已变化，请重新读取')
      pending.current = null
      setView(data)
    }).catch((e: unknown) => {
      if (!ctrl.signal.aborted) setError(e instanceof Error ? e.message : '读取资料范围失败')
    })
    return () => {
      ctrl.abort()
      pending.current?.abort()
    }
  }, [root, project, task, revision, state])

  const disabled = !!view && view.policy !== '' && view.policy !== 'review'
  // 保留输入中的空值，等行号完整有效再允许预览，不能把清空的结束行误解为授权剩余全文。
  const range = readme && { from: Number(readme.from), to: Number(readme.to) }
  const invalidRange = !!range && (!Number.isSafeInteger(range.from) || !Number.isSafeInteger(range.to) ||
    range.from < 1 || range.to < range.from || range.to - range.from >= 80)
  const input = { session: view?.session, code: selectedCode(code), readme: range, task_id: task, question, project: chosen.includes('project'), task: chosen.includes('task'), note: chosen.includes('note'),
    // 只提交用户核对过的身份和版本，标题由服务端从受限历史重新读取。
    commits: commits.map(({ id, at, revision }) => ({ id, at, revision })),
    pages: pages.map(({ id, at }) => ({ id, at })) }

  /** 无参撤销当前项目在设备端的待确认和在途请求，返回 Promise<void>。网络失败时提示用户核对服务端状态。 */
  async function stop() {
    if (revoking.current || state !== 'ready') return
    revoking.current = true
    reset()
    setState('stopping')
    try {
      // 停止请求独立于已中止的会话。即使本次撤销先触发了项目事件，或用户关闭弹窗，也要等服务端完成。
      // 回执只影响当前组件，不把它写到新项目。没有明确成功时保留未确认提示，不替用户自动重发。
      const result = await api<unknown>(root + '/stop', { method: 'POST', body: '{}' })
      setState(matchesStop(result, project) ? 'stopped' : 'unknown')
    } catch {
      setState('unknown')
    } finally {
      revoking.current = false
    }
  }

  /** 无参提交项目规则，返回 Promise<void>。携带显示时的会话和项目版本，失败需重新核对，不能覆盖其他设备的选择。 */
  async function changePolicy() {
    if (revoking.current || pending.current || state !== 'ready' || !view || busy) return
    const ctrl = new AbortController()
    pending.current = ctrl
    setBusy(true)
    setError('')
    try {
      await api(root + '/policy', { method: 'POST', signal: ctrl.signal,
        body: JSON.stringify({ session: view.session, updated_at: view.updated_at, policy: disabled ? 'review' : 'disabled' }) })
      // 即使错过项目事件，权限写入也会使原窗口失效。收到响应后不自动申请新的资料范围。
      if (!ctrl.signal.aborted) pause()
    } catch (e) {
      if (!ctrl.signal.aborted) {
        pause()
        setError(e instanceof Error ? e.message : '请核对最新项目限制')
      }
    }
  }

  /** 接收 approval（单次预览回执）与 evidence（已核对的本轮来源），返回 Promise<void>。发送只使用当前问题和范围，取消和失败不重放。 */
  async function send(approval: AIApproval, evidence?: Evidence) {
    if (revoking.current || pending.current || state !== 'ready' || !view || busy || disabled || !evidence) return
    const ctrl = new AbortController()
    pending.current = ctrl
    setBusy(true)
    setError('')
    try {
      const answer = await api<Answer>(root + '/ask', { method: 'POST', signal: ctrl.signal, timeoutMs: 100000, body: JSON.stringify({ ...input, ...approval }) })
      if (ctrl.signal.aborted || pending.current !== ctrl) return
      if (!matchesAnswer(evidence, answer)) throw new Error('回答来源与预览不符，请重新核对资料')
      setTurns(old => [{ ...answer, question }, ...old].slice(0, 8))
      setQuestion('')
      setChosen([])
      setPages([])
      selectCommits([])
      setReadme(undefined)
    } catch (e) {
      if (!ctrl.signal.aborted) {
        // 网络故障时无法区分会话撤权与模型错误。清空资料后等待用户重新核对，不能自动重发查询。
        pause()
        setError(e instanceof Error ? e.message : '本次回答未完成')
      }
    } finally {
      // 重读或切换期间可能已有另一请求接管会话，迟到的清理不能解锁新请求。
      if (pending.current === ctrl) {
        pending.current = null
        setBusy(false)
      }
    }
  }

  /** 无参数、无返回值。关闭只取消本窗口等待，不能当作项目停止回执，已单独发出的停止请求继续执行。 */
  function dismiss() {
    pending.current?.abort()
    close()
  }

  return <Dialog title={task ? '任务助手' : '项目助手'} wide="xl" onClose={dismiss}
    description="只使用已保存的资料。每轮单独确认，不发送历史问答，关闭、切换标签页或离线会清空会话。"
    footer={<button type="button" className="ui-btn" onClick={dismiss}>{busy ? '取消本窗口等待并关闭' : '关闭'}</button>}>
    <div className="space-y-4 text-[13px]">
      {error && <Notice tone="error">{error} {state === 'ready' &&
        <button type="button" className="ui-btn ui-btn-sm" onClick={reset}>重新读取</button>}</Notice>}
      {state === 'stopping' && <p role="status">正在撤销本机项目 AI 确认…</p>}
      {state === 'stopped' && <p role="status">已停止本机项目 AI 并撤销确认。已发送的数据无法追回。</p>}
      {state === 'unknown' && <Notice tone="warn">当前窗口已停止等待，未能确认其他窗口的停止状态。</Notice>}
      {state === 'paused' && <p role="status">资料或授权可能已变化，已清空上次会话。</p>}
      {state !== 'ready' && state !== 'stopping' &&
        <button type="button" className="ui-btn" onClick={() => { setError(''); setState('ready') }}>重新核对资料</button>}
      {state === 'ready' && !view && !error && <p role="status">正在核对可用资料…</p>}
      {view && <>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <strong>{view.name}{view.task_title && ' · ' + view.task_title}</strong>
          <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => setConfirmPolicy(!confirmPolicy)}>
            {disabled ? '恢复逐次确认' : '禁止此项目使用 AI'}
          </button>
        </div>
        {/* 禁用期间仍可撤销其他窗口尚未提交的恢复确认。停止只更新本机代次，不会解除项目禁令。 */}
        {!confirmPolicy && <details>
          <summary className="cursor-pointer">停止本机项目 AI 与撤销确认</summary>
          <p>影响本机此项目的所有任务和窗口。已发送的数据无法追回，手工交接的代理需在外部停止。
            {disabled ? '项目仍将禁止使用 AI，其他窗口恢复前需重新核对。' : '新请求仍可重新预览。'}</p>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => void stop()}>
            确认停止并撤销
          </button>
        </details>}
        {!disabled && !!view.recent?.length && <details>
          <summary className="cursor-pointer">打开时的本机调用记录（最近五次）</summary>
          {view.recent.map(item => <p key={item.at}>{new Date(item.at).toLocaleString()} · {actions[item.action] ?? '模型调用'}
            {item.level && ' · ' + item.level}
            {item.kinds?.map(kind => ' · ' + labels[kind])}{item.files ? ' · ' + item.files + ' 个文件' : ''} · {item.success ? '完成' : '中止或失败'}</p>)}
        </details>}
        {confirmPolicy && <div className="space-y-2 rounded-lg bg-surface-sunken p-3">
          <p>{disabled ? '恢复后，每次发送仍需单独核对。' : '项目与全部任务将停止使用 AI。已发送的内容无法撤回。'}此设置随项目同步。</p>
          <button type="button" disabled={busy} className="ui-btn" onClick={() => void changePolicy()}>确认更改</button>
          <button type="button" disabled={busy} className="ui-btn" onClick={() => setConfirmPolicy(false)}>取消</button>
        </div>}
        {disabled ? <p>此项目已禁止使用 AI。</p> : !view.configured ? <p>请先在面板设置中配置 AI 模型。</p> : !confirmPolicy && <>
          <fieldset disabled={busy} className="space-y-2">
            <legend className="font-medium">选择本轮发送的资料</legend>
            {(['project', ...(task ? ['task'] as const : []), 'note'] as const).map(kind =>
              <label key={kind} className="flex items-center gap-2">
                <input type="checkbox" disabled={kind === 'note' && (!view.has_note || !notes || pages.length > 0)} checked={chosen.includes(kind)}
                  onChange={e => setChosen(e.target.checked ? [...chosen, kind] : chosen.filter(k => k !== kind))} />
                {kind === 'note' ? '快速选择主笔记' : labels[kind]}{kind === 'note' && !view.has_note && '（未关联或不可用）'}
              </label>)}
            {notes && !chosen.includes('note') && <AssistantMaterials root={root} pages={pages} change={setPages} />}
            <label className="flex items-center gap-2">
              <input type="checkbox" checked={!!readme} onChange={event => setReadme(event.target.checked ? { from: '1', to: '30' } : undefined)} />
              根目录 README.md 摘录（本机 HEAD 已提交版本）
            </label>
            {readme && <div className="space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <label>起始行 <input type="number" min={1} step={1} className="ui-input w-24" value={readme.from}
                  onChange={event => setReadme({ ...readme, from: event.target.value })} /></label>
                <label>结束行 <input type="number" min={1} step={1} className="ui-input w-24" value={readme.to}
                  onChange={event => setReadme({ ...readme, to: event.target.value })} /></label>
              </div>
              <p className="text-xs text-muted">最多 80 行、4000 字节，超过文件末尾时取到最后一行。疑似敏感内容无法发送。</p>
              {invalidRange && <p role="alert">请填写从 1 开始的连续行范围，最多 80 行。</p>}
            </div>}
            <AssistantMaterials root={root} kind="commit" task={task} pages={commits} change={selectCommits} />
            {commits.length > 0 && <AssistantCode key={commits.map(item => item.id).join(',')} root={root} task={task} commits={commits} draft={code} change={setCode} />}
            <textarea aria-label="本轮问题" className="ui-textarea w-full" rows={3} maxLength={1000} value={question}
              placeholder="例如，根据所选资料，验收前还缺哪些信息？" onChange={e => setQuestion(e.target.value)} />
          </fieldset>
          <AIReviewButton url={root + '/ask'} input={input} disabled={busy || state !== 'ready' || invalidRange || (!!code && !input.code) || (!chosen.length && !pages.length && !commits.length && !readme) || !question.trim()}
            className="ui-btn ui-btn-primary" onSend={send}>{busy ? '正在生成…' : '预览并核对模型'}</AIReviewButton>
          {turns.map(turn => <AssistantTurn key={turn.answered_at} turn={turn} project={project} close={dismiss} />)}
        </>}
      </>}
    </div>
  </Dialog>
}

/** 接收 turn（服务端已核对的单轮回答）、project（当前项目）和 close（关闭会话回调），返回按推断、缺口和建议分组的来源核对区。
 * 每轮独立持有资料节点，编号不能越过本轮访问其他问答。模型只提供纯文本，实际跳转始终使用服务端来源。
 */
function AssistantTurn({ turn, project, close }: { turn: Turn; project: string; close: () => void }) {
  const entries = useRef(new Map<number, HTMLDetailsElement>())
  const trigger = useRef<HTMLButtonElement | null>(null)
  const [active, setActive] = useState<number>()

  /** 接收 number（本轮从一开始的资料序号）及 origin（触发按钮），无返回值。
   * 只展开已交给当前会话的材料，不触发网络请求。节点已卸载或编号不在本轮时忽略。
   */
  function locate(number: number, origin: HTMLButtonElement) {
    const entry = entries.current.get(number)
    if (!entry) return
    trigger.current = origin
    setActive(number)
    entry.open = true
    entry.querySelector('summary')?.focus({ preventScroll: true })
    entry.scrollIntoView({ block: 'nearest' })
  }

  /** 无参数或返回值。将焦点交还到引用按钮，若来源变化导致节点被卸载则静默退出。 */
  function returnToAnswer() {
    if (trigger.current?.isConnected) trigger.current.focus()
    trigger.current = null
    setActive(undefined)
  }

  /** 接收 source（本轮服务端确认的来源），无返回值。导航只使用受信的模块、项目与实体标识，不执行回复中的地址或指令。 */
  function visit(source: Source) {
    close()
    if (source.kind === 'note') return openLink({ module: 'notes', tab: source.id })
    const commit = source.kind === 'commit' || source.kind === 'readme' || source.kind === 'code' || source.kind === 'diff'
    openLink({ module: 'projects', tab: project, ref: commit ? 'commit:' + source.id : source.kind === 'task' ? 'task:' + source.id : undefined })
  }

  /** 接收 text（栏目原文）及 requireSource（是否提示推断缺少引用），返回纯文本行和本轮资料按钮，无网络错误。 */
  function renderLines(text: string, requireSource = false) {
    return citationLines(text, turn.sources.length).map((line, index) => <div key={index} className="space-y-1">
      <p className="whitespace-pre-wrap break-words">{line.text || '\u00a0'}</p>
      <div className="flex flex-wrap items-center gap-1 text-xs text-muted">
        {line.numbers.map(number => <button key={number} type="button" className="ui-btn ui-btn-sm"
          onClick={event => locate(number, event.currentTarget)}>
          核对资料 {number} · {labels[turn.sources[number - 1].kind]}
        </button>)}
        {line.overflow ? <span>其余内容请对照本轮资料手动核对</span> : line.invalid ?
          <span>有引用编号无效，请核对原文</span> :
          requireSource && line.text.trim() && !line.numbers.length && <span>此条推断未标注可定位的资料</span>}
      </div>
    </div>)
  }

  return <article className="space-y-2 border-t pt-3">
    <strong className="break-words">{turn.question}</strong>
    <p className="text-xs text-muted">{new Date(turn.answered_at).toLocaleString()} · 引用编号由模型标注，结论需对照原文核实。</p>
    <h4 className="font-medium">推断</h4>
    {turn.inference ? renderLines(turn.inference, true) : <p>未给出推断</p>}
    <h4 className="font-medium">证据缺口</h4>
    {turn.gaps ? renderLines(turn.gaps) : <p>模型未单列缺口，资料完整性仍需核对。</p>}
    <h4 className="font-medium">建议</h4>
    {turn.suggestion ? renderLines(turn.suggestion) : <p>未单独给出建议</p>}
    <h4 className="font-medium">本轮资料（{turn.sources.length}）</h4>
    {turn.sources.map((source, index) => <details key={source.kind + ':' + source.id}
      ref={node => {
        // 回调以当前轮次的本地序号登记节点，卸载即释放，不在浏览器存储中保留资料引用。
        if (node) entries.current.set(index + 1, node)
        else entries.current.delete(index + 1)
      }}>
      <summary className="cursor-pointer break-words">{index + 1}. {labels[source.kind]}{(source.file || source.kind === 'commit' || source.kind === 'readme') && ' ' + source.id.slice(0, 10)}{source.file && ' · ' + source.file} · {new Date(source.updated_at).toLocaleString()}</summary>
      <pre className="max-h-44 overflow-auto whitespace-pre-wrap break-all bg-surface-sunken p-2">{source.text}</pre>
      <div className="flex flex-wrap gap-2">
        {active === index + 1 && <button type="button" className="ui-btn ui-btn-sm" onClick={returnToAnswer}>返回引用处</button>}
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => visit(source)}>
          {source.file || source.kind === 'readme' ? '打开对应提交' : '打开来源'}
        </button>
      </div>
    </details>)}
  </article>
}
