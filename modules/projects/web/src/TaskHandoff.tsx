/** 手工代理交接只生成本机文件和任务编辑候选。工作树、简报、回报及确认均不持久化。 */
import { useResourceSuspension } from './useResourceVisibility'
import { useAIReviewExpiry } from './AIReview'
import { useCallback, useEffect, useRef, useState } from 'react'
import { BriefTemplates, readTemplates, templateLabel } from './BriefTemplates'
import { AssistantMaterials, type Material } from './AssistantMaterials'
import { api, Dialog, Notice, useFeatures, useLiveEvent } from './runtime'
import { useHiddenFeatures } from './ProjectDisplaySettings'
import { readWorkspace, type TaskTree, type TaskWorkspace } from './taskWorkspace'
import { developmentKey } from './taskDevelopmentRefs'
import { matchesBrief, matchesSession, matchesStop, sameAssistantSession, type AssistantSession, type BriefScope } from './assistantSession'
import { fitsReport, matchesHandoffReview, readReportFile, type Review } from './handoffReport'
import type { Task } from './api'

/** 采纳回调只接受待关联提交，由任务表单沿用原保存与冲突检查。 */
type Props = { task: Task; selected: string[]; change: (next: string[]) => void }
/** 单个补丁仅供本机查看，切换文件、范围或回报时立即丢弃。 */
type HandoffPatch = { level: string; revision: string; file: string; patch?: string; unavailable?: string }
const changeKinds = { A: '新增', D: '删除', M: '修改', T: '类型变化' }

/** 接收任务、当前关联与编辑回调（Props），返回手工交接入口，无异常。隐藏助手时不加载仓库。 */
export function TaskHandoff(props: Props) {
  const hidden = useHiddenFeatures()
  const notes = useFeatures().enabled('notes')
  if (hidden.has('assist')) return null
  return <HandoffLauncher key={JSON.stringify([props.task.project_id, props.task.id, props.task.updated_at, notes])} {...props} notes={notes} />
}

/** 接收任务与笔记可用状态（Props 和布尔值），返回当前任务独立的窗口入口，无异常。切换范围后需要用户主动重新打开。 */
function HandoffLauncher({ notes, ...props }: Props & { notes: boolean }) {
  const [opened, setOpened] = useState(false)
  const [managing, setManaging] = useState(false)
  return <>
    <button type="button" className="ui-btn" onClick={() => setOpened(true)}>手工交接</button>
    <button type="button" className="ui-btn" onClick={() => setManaging(true)}>交接模板</button>
    {managing && <BriefTemplates key={props.task.project_id} root={'/api/projects-hub/' + encodeURIComponent(props.task.project_id)} close={() => setManaging(false)} />}
    {opened && <HandoffDialog notes={notes} {...props} close={() => setOpened(false)} />}
  </>
}

/**
 * 接收任务、已选引用、采纳回调及关闭函数，返回简报和回报核对对话框。
 * 网络和格式错误只在本窗口显示，关闭与授权撤销中断请求，任何路径都不会直接更改仓库。
 */
function HandoffDialog({ task, selected, change, close, notes }: Props & { notes: boolean; close: () => void }) {
  const root = '/api/projects-hub/' + encodeURIComponent(task.project_id)
  const [workspace, setWorkspace] = useState<TaskWorkspace>()
  const [path, setPath] = useState('')
  const [template, setTemplate] = useState('feature')
  const [library, setLibrary] = useState<Awaited<ReturnType<typeof readTemplates>>>()
  const [libraryError, setLibraryError] = useState('')
  const [templateID, setTemplateID] = useState('')
  const extra = library?.items.find(item => item.id === templateID)
  const [instructions, setInstructions] = useState(false)
  const [targets, setTargets] = useState('')
  // 只忽略空行，不自动去掉斜线、空格或上级片段，避免用户核对的名称和服务端实际读取的目标不同。
  const directories = targets.split('\n').filter(line => line !== '')
  const [draft, setDraft] = useState('')
  const [preview, setPreview] = useState<{ body: string; confirmation: string }>()
  const [pages, setPages] = useState<Material[]>([])
  const [materialVersion, setMaterialVersion] = useState(0)
  const handoff = root + '/tasks/' + encodeURIComponent(task.id) + '/handoff'
  const attachments = pages.map(({ id, at }) => ({ id, at }))
  const [base, setBase] = useState('')
  const [raw, setRaw] = useState('')
  const [review, setReview] = useState<Review>()
  const [patch, setPatch] = useState<HandoffPatch>()
  const [picked, setPicked] = useState<string[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [stopState, setStopState] = useState<'ready' | 'stopping' | 'stopped' | 'unknown'>('ready')
  const revoking = useRef(false)
  const controller = useRef<AbortController | null>(null)
  const tree = workspace?.trees.find(row => row.path === path)
  const level = template === 'review' ? 'L1' : 'L2'
  const reportFits = fitsReport(raw)
  const treeVersion = workspace?.tree_versions?.[path]
  const briefScope: BriefScope = { session: workspace?.handoff_session, tree_version: treeVersion ?? '', level, template,
    template_id: templateID, instructions, targets: directories.join('\n') }
  /** 无参数和返回值。超时只作废已组装的资料和下载确认，不清空用户手写的简报。 */
  const expire = useCallback(() => {
    setPreview(undefined)
    setError('简报预览已过期，请重新核对')
  }, [])
  useAIReviewExpiry(preview, expire)

  // 用户可能切到外部代理复制回报。保留可编辑简报和粘贴区，只废弃临时授权与本机核对结果。
  // 先同步中止下载和采纳，避免后台完成的异步操作创建文件或把提交加入任务。
  useResourceSuspension(() => {
    controller.current?.abort()
    setBusy(false)
    setMaterialVersion(value => value + 1)
    setPages([])
    setPreview(undefined)
    discardReview()
    if (busy || preview || pages.length || review) setError('页面已离开前台或网络中断，请重新选择资料并核对结果')
  })

  /** 接收宿主事件，撤权、任务变化和工作区重置时关闭窗口，无返回值或异常。 */
  useLiveEvent(event => {
    // 本窗口发起停止时，项目事件可能比 HTTP 回执先到。撤权后只显示停止状态，不能把事件误作成功。
    if (revoking.current && event.type === 'projects.changed') return
    if (['projects.changed', 'reset', 'features.changed'].includes(event.type)) {
      controller.current?.abort()
      close()
    } else if (event.type === 'notes.changed' && notes && draft) {
      // 授权资料从未写入编辑框。重建选择器并撤销相关请求，保留用户手写的简报内容。
      setMaterialVersion(value => value + 1)
      if (pages.length) {
        controller.current?.abort()
        setBusy(false)
        setPages([])
        setPreview(undefined)
        setError('项目资料已更新，请重新选择摘录并核对简报')
      }
    }
  })

  /** 无参读取当前设备的候选。返回卸载取消函数，失败时不允许用自行输入的目录替代。 */
  useEffect(() => {
    if (stopState !== 'ready') return
    const ctrl = new AbortController()
    // 工作树和模板的初始化独立于导出操作。切换标签页不会让尚未打开选择器的窗口永久卡在加载中。
    /** 无参异步加载，返回 Promise<void>，限制或网络错误只显示给当前会话。 */
    async function load() {
      try {
        const current = await readWorkspace(task.project_id, task.id, ctrl.signal, true)
        if (ctrl.signal.aborted) return
        if (!matchesSession(current.handoff_session, task.project_id, task.id) || !current.tree_versions) {
          throw new Error('无法核对交接窗口，请更新服务后重新打开')
        }
        if (current.base.task_version !== task.updated_at) throw new Error('任务版本已变化，请重新打开任务再交接')
        setWorkspace(current)
        // 先展示可用的内置模板。模板库失败只影响扩展选项，不覆盖另一个进行中的交接操作。
        try {
          const result = await readTemplates(root, ctrl.signal)
          if (ctrl.signal.aborted) return
          if (result.scope !== current.template_scope || result.updated_at !== current.base.project_version) throw new Error('项目已更新')
          setLibrary(result)
        } catch {
          if (!ctrl.signal.aborted) setLibraryError('项目模板暂不可用，可继续使用内置模板或重新打开交接。')
        }
      } catch (e) {
        if (!ctrl.signal.aborted) setError(e instanceof Error ? e.message : '无法加载工作树')
      }
    }
    void load()
    return () => { ctrl.abort(); controller.current?.abort() }
  }, [root, task.id, task.project_id, task.updated_at, stopState])

  /** 接收 value（内置类型或项目模板标识），无返回或异常。变更模板会撤回此前的回报核对与下载确认。 */
  function chooseTemplate(value: string) {
    const row = library?.items.find(item => item.id === value)
    setTemplateID(row?.id ?? '')
    setTemplate(row?.kind ?? value)
    setPreview(undefined)
    discardReview()
  }

  /** 无参撤回上次核对的所有证据与勾选，无返回值。旧补丁不能在用户更换基线后继续显示。 */
  function discardReview() {
    setPatch(undefined)
    setReview(undefined)
    setPicked([])
  }

  /** 接收本机所选文件（File），仅填入当前窗口，返回 Promise<void>。读取失败保留原文，离开窗口后忽略迟到结果。 */
  async function importReport(file: File) {
    if (busy || document.hidden) return
    const ctrl = new AbortController()
    controller.current = ctrl
    setBusy(true)
    setError('')
    setPreview(undefined)
    discardReview()
    try {
      // 文件中的任务与起点均由代理声明，不得覆盖用户对照原简报选择的范围。
      const content = await readReportFile(file)
      if (!ctrl.signal.aborted && controller.current === ctrl && !document.hidden) setRaw(content)
    } catch (e) {
      if (!ctrl.signal.aborted) setError(e instanceof Error ? e.message : '读取回报失败')
    } finally {
      if (controller.current === ctrl && !ctrl.signal.aborted) setBusy(false)
    }
  }

  /** 接收 operation（读取补丁或复核勾选）与 file（补丁路径），返回 Promise<void>。
   * 每次提交同一份回报及版本。停止、切换工作树、任务变化或请求失败后丢弃旧候选，不能直接使用浏览器保存的提交。
   */
  async function verify(operation: 'patch' | 'selection', file?: string) {
    if (!workspace || !tree || !treeVersion || !review || busy) return
    const ctrl = new AbortController()
    controller.current = ctrl
    setBusy(true)
    setError('')
    setPatch(undefined)
    try {
      const body = JSON.stringify({
        tree: { ...tree, head: base.trim() }, session: workspace.handoff_session, tree_version: treeVersion, template, template_id: templateID, directories, revision: review.revision, file,
        selected: operation === 'selection' ? picked : undefined, result: raw,
        task_version: workspace.base.task_version, project_version: workspace.base.project_version,
      })
      const opts = { method: 'POST', signal: ctrl.signal, timeoutMs: 25000, body }
      const url = handoff + '/' + operation
      if (operation === 'patch') {
        const result = await api<HandoffPatch>(url, opts)
        if (ctrl.signal.aborted) return
        if (result.level !== level || result.revision !== review.revision || result.file !== file || !((typeof result.patch === 'string' && result.patch.length > 0 && result.unavailable === undefined) ||
            (typeof result.unavailable === 'string' && result.unavailable.length > 0 && result.patch === undefined))) {
          throw new Error('文件核对结果不一致，请重新导入回报')
        }
        setPatch(result)
        return
      }
      const result = await api<{ level: string; revision: string; commits: string[] }>(url, opts)
      if (ctrl.signal.aborted) return
      if (level !== 'L2' || result.level !== level || result.revision !== review.revision || !Array.isArray(result.commits) || result.commits.length !== picked.length ||
          !picked.length || new Set(picked).size !== picked.length ||
          result.commits.some((id, i) => id !== picked[i] || !review.report.commits?.includes(id))) {
        throw new Error('勾选的提交已变化，请重新核对')
      }
      change([...new Set([...selected, ...result.commits.map(id => developmentKey('commit', id))])])
      close()
    } catch (e) {
      if (!ctrl.signal.aborted) {
        discardReview()
        setError(e instanceof Error ? e.message : '本机复核失败，请重新核对回报')
      }
    } finally {
      if (!ctrl.signal.aborted) setBusy(false)
    }
  }

  /** 提交 operation（手工步骤）和所选工作树 row（TaskTree），返回 Promise<void>。失败不生成文件，也不保留旧回报候选。 */
  async function request(operation: 'draft' | 'preview' | 'report', row: TaskTree) {
    if (!workspace || !treeVersion || busy) return
    const ctrl = new AbortController()
    controller.current = ctrl
    setBusy(true)
    setError('')
    discardReview()
    setPreview(undefined)
    try {
      const body = JSON.stringify({
        session: workspace.handoff_session, tree_version: treeVersion, tree: operation === 'report' ? { ...row, head: base.trim() } : row,
        task_version: workspace.base.task_version, project_version: workspace.base.project_version,
        template, template_id: templateID, directories, instructions: operation !== 'report' && instructions, body: operation === 'preview' ? draft : undefined,
        pages: operation === 'preview' ? attachments : undefined,
        // 保留原件交由服务端逐字段核对，避免浏览器将重复的任务编号、起点或测试结论静默合并。
        result: operation === 'report' ? raw : undefined,
      })
      const url = handoff + '/' + operation
      const opts = { method: 'POST', body, signal: ctrl.signal, timeoutMs: 25000 }
      if (operation === 'report') {
        const verified = await api<Review & { session: AssistantSession }>(url, opts)
        if (!sameAssistantSession(workspace.handoff_session, verified?.session) || !matchesHandoffReview(verified, raw, { task: task.id, base: base.trim(), treeVersion, level, directories })) {
          throw new Error('回执与原文或工作树范围不一致，请重新核对')
        }
        if (!ctrl.signal.aborted) setReview(verified)
      } else {
        const data = await api<BriefScope & { body: string; confirmation?: string }>(url, opts)
        if (ctrl.signal.aborted) return
        // 旧服务即使忽略新字段也可能返回有效的根目录草稿，检测到范围缺失时不能继续预览或下载。
        if (!matchesBrief(data, briefScope)) throw new Error('简报与当前任务、模板或目录不符，请重新核对交接范围')
        if (operation === 'draft') setDraft(data.body)
        else if (data.confirmation && data.body) setPreview({ body: data.body, confirmation: data.confirmation })
        else throw new Error('当前服务无法核对简报授权，请更新服务后重试')
      }
    } catch (e) {
      if (!ctrl.signal.aborted) setError(e instanceof Error ? e.message : '核对失败')
    } finally {
      if (!ctrl.signal.aborted) setBusy(false)
    }
  }

  /** 无参下载当前已核对的 Markdown，无返回值。再次核对策略和工作树，版本失效时不导出旧内容。 */
  async function download() {
    if (!tree || !treeVersion || !workspace || busy || !preview) return
    const ctrl = new AbortController()
    controller.current = ctrl
    setBusy(true)
    setError('')
    // 点击即消费本次确认。保存当前闭包的预览用于比对，界面不再保留可重复点击的下载入口。
    setPreview(undefined)
    try {
      const data = await api<BriefScope & { body: string }>(handoff + '/export', {
        method: 'POST', signal: ctrl.signal, timeoutMs: 25000,
        body: JSON.stringify({ tree, session: workspace.handoff_session, tree_version: treeVersion, body: draft, template, template_id: templateID, directories, instructions, pages: attachments, confirmation: preview.confirmation,
          task_version: workspace.base.task_version, project_version: workspace.base.project_version }),
      })
      if (ctrl.signal.aborted || document.hidden) return
      if (!matchesBrief(data, briefScope) || data.body !== preview.body) throw new Error('内容已变化，请重新预览')
      const url = URL.createObjectURL(new Blob([data.body], { type: 'text/markdown;charset=utf-8' }))
      const link = document.createElement('a')
      link.href = url
      link.download = 'task-' + task.number + '-handoff.md'
      link.click()
      window.setTimeout(() => URL.revokeObjectURL(url), 1000)
    } catch (e) {
      if (!ctrl.signal.aborted) {
        setPreview(undefined)
        setError(e instanceof Error ? e.message : '下载失败')
      }
    } finally {
      if (!ctrl.signal.aborted) setBusy(false)
    }
  }

  /** 接收工作树选项的绝对路径（string），只在已加载的列表中匹配，无返回值或异常。切换时废弃旧材料。 */
  function choose(next: string) {
    setPath(next)
    setBase(workspace?.trees.find(item => item.path === next)?.head ?? '')
    setTargets('')
    setInstructions(false)
    setDraft('')
    setPreview(undefined)
    setRaw('')
    setPages([])
    discardReview()
    setError('')
  }

  /** 无参撤销本机项目确认，返回 Promise<void>。网络中断或回执缺失只提示未确认，绝不替用户重新发起交接。 */
  async function stop() {
    if (revoking.current || !window.confirm('停止本机此项目的所有 AI 请求并清空交接草稿？已下载的简报和外部代理仍需自行处理。')) return
    revoking.current = true
    controller.current?.abort()
    setStopState('stopping')
    setBusy(false)
    choose('')
    setWorkspace(undefined)
    setLibrary(undefined)
    try {
      // 停止请求不能与正在撤销的读取共用取消信号。关闭窗口后仍要把撤销请求送达工作台。
      const result = await api<unknown>(root + '/ai/stop', { method: 'POST', body: '{}' })
      setStopState(matchesStop(result, task.project_id) ? 'stopped' : 'unknown')
    } catch {
      setStopState('unknown')
    }
  }

  /** 无参数、无返回值。同步废弃请求，避免关闭动画期间迟到的回执触发下载或把提交加入其他任务。 */
  function dismiss() {
    controller.current?.abort()
    close()
  }

  return <Dialog title={'交接任务 #' + task.number} wide="xl" onClose={dismiss}
    description="仅使用已保存的任务。不会启动代理、运行命令或自动验收。切换标签页后需重新核对，关闭后清空草稿和核对结果。"
    footer={<>
      {stopState === 'ready' && workspace && <button type="button" className="ui-btn" onClick={() => void stop()}>停止本机项目 AI 并撤销确认</button>}
      <button type="button" className="ui-btn" onClick={dismiss}>关闭</button>
    </>}>
    {stopState === 'stopping' && <p role="status">正在撤销本机项目确认…</p>}
    {stopState === 'stopped' && <p role="status">已撤销本机确认。请另行停止外部代理，并核对已下载的简报和工作树改动。</p>}
    {stopState === 'unknown' && <p role="alert">未收到停止回执。当前窗口已清空，请在项目助手重新核对并停止。</p>}
    <fieldset className="space-y-3 text-[13px]" disabled={busy}>
      {error && <Notice tone="error">{error}</Notice>}
      {stopState === 'ready' && !workspace && !error && <p role="status">正在读取工作树…</p>}
      {stopState === 'ready' && workspace && <>
        <label>选择工作树（建议先在研发关联中创建隔离工作树）
          <select className="ui-select w-full" value={path} onChange={e => choose(e.target.value)}>
            <option value="">请选择</option>
            {workspace.trees.map(item => <option key={item.path} value={item.path}>
              {item.path === workspace.base.root ? '当前目录' : '关联工作树'} · {item.branch || '游离提交'} · {item.path}
            </option>)}
          </select>
        </label>
        {tree && !treeVersion && <Notice tone="error">无法核对工作树目录，请检查锁定状态和服务版本后重新打开。</Notice>}
        {tree && treeVersion && <>
          <p className="break-all font-mono">{tree.head}</p>
          <label className="block">目标子目录（可选，每行一个，最多五个）
            <textarea className="ui-textarea w-full font-mono" rows={2} maxLength={1284} value={targets} disabled={!!draft}
              placeholder="例如 src/pages" onChange={event => {
                setTargets(event.target.value)
                setPreview(undefined)
                discardReview()
                setError('')
              }} />
          </label>
          <p className="text-xs text-muted">填写起始提交中已有的仓库相对目录，最多八层。下载会附上目标，导入回报时按此标出范围外的文件。重新打开后请对照原简报填写，留空不判断范围。</p>
          <p>{template === 'review' ? 'L1 · 只读审阅，回报仅供查看。' : 'L2 · 仅生成候选，勾选后仍需手动保存。'}此处无法约束外部代理的实际权限。</p>
          <div className="flex flex-wrap items-center gap-2">
            <select aria-label="交接模板" className="ui-select" disabled={!!draft} value={templateID || template} onChange={e => chooseTemplate(e.target.value)}>
              <option value="feature">功能开发</option><option value="fix">缺陷修复</option><option value="review">只读审阅</option>
              {!!library?.items.length && <optgroup label="项目模板">
                {library.items.map(item => <option key={item.id} value={item.id}>{templateLabel(item)}</option>)}
              </optgroup>}
            </select>
            <label><input type="checkbox" disabled={!!draft} checked={instructions} onChange={e => setInstructions(e.target.checked)} /> 附带起始提交中{directories.length ? '从根到各目标目录的' : '根目录的'} AGENTS.md</label>
            {instructions && <p className="w-full text-xs text-muted">规则合计最多 12000 字节，仅取已提交的普通文件。请手工补充更深层目录和未提交的规则。</p>}
            {draft ? <button type="button" className="ui-btn" onClick={() => { setDraft(''); setPages([]); setPreview(undefined) }}>清空并重选模板</button> :
              <button type="button" className="ui-btn" onClick={() => void request('draft', tree)}>生成可编辑简报</button>}
          </div>
          {libraryError && <p role="status">{libraryError}</p>}
          {extra && <details><summary>查看模板补充说明 · {extra.name}</summary>
            <p className="whitespace-pre-wrap break-words">{extra.text}</p>
          </details>}
          {!!draft && <>
            <textarea aria-label="Markdown 简报" className="ui-textarea w-full" rows={10} value={draft} onChange={e => { setDraft(e.target.value); setPreview(undefined) }} />
            {notes && <>
              <p className="text-xs text-muted">可选资料只附在本次简报中。预览和下载时重新核权，每篇取前 4500 字节、最多 300 行，超出会标注截断。</p>
              <AssistantMaterials key={materialVersion} root={handoff} pages={pages} change={next => { setPages(next); setPreview(undefined) }} />
            </>}
            <button type="button" className="ui-btn" onClick={() => void request('preview', tree)}>预览脱敏内容与回报格式</button>
          </>}
          {preview && <>
            <pre className="max-h-72 overflow-auto whitespace-pre-wrap break-all bg-surface-sunken p-3">{preview.body}</pre>
            <p>请人工核对约束、敏感信息与起点，确认在五分钟内有效，仅限一次。下载后由你决定是否交付给外部代理。</p>
            <button type="button" className="ui-btn ui-btn-primary" onClick={() => void download()}>确认下载 Markdown</button>
          </>}
          <h4 className="font-medium">导入代理回报</h4>
          <label>原简报的起始提交（重新打开时从简报核对）
            <input className="ui-input w-full" value={base} onChange={e => { setBase(e.target.value); discardReview() }} />
          </label>
          <label className="block">从本机选择 JSON 文件（UTF-8，最多 64000 字节）
            <input type="file" className="block w-full" accept=".json,application/json" onChange={event => {
              // 清空文件控件，允许修正后再次选择同一文件。只保留原文，不记录文件路径。
              const file = event.currentTarget.files?.[0]
              event.currentTarget.value = ''
              if (file) void importReport(file)
            }} />
          </label>
          <p className="text-xs text-muted">也可以直接粘贴。选择文件会替换下方原文，点击核对后才提交给工作台。</p>
          <textarea aria-label="代理回报 JSON" className="ui-textarea w-full" rows={4} placeholder="粘贴简报约定的 JSON 回报" maxLength={64000}
            value={raw} onChange={e => { setRaw(e.target.value); discardReview() }} />
          {!reportFits && <p role="alert">回报超过 64000 字节，请缩短后再核对。</p>}
          <button type="button" className="ui-btn" disabled={!raw.trim() || !reportFits || !base.trim()} onClick={() => void request('report', tree)}>核对任务和提交范围</button>
          {review && <div className="space-y-2 break-words">
            <p className="font-medium">代理自报 · 未经本机复验</p>
            <p className="whitespace-pre-wrap">{review.report.summary}</p>
            <p>变更文件 · {review.report.files?.join('、') || '未报告'}</p>
            <p>测试命令与结果 · {review.report.tests?.join('、') || '未报告'}</p>
            <p>未完成 · {review.report.pending?.join('、') || '未报告'}</p>
            <p>风险 · {review.report.risks?.join('、') || '未报告'}</p>
            <p className="font-medium">本机已提交差异 · 截至 {review.head.slice(0, 12)}</p>
            <p className="text-xs text-muted">按起点与当前提交比较，不含未提交改动。重命名按删除和新增列出，补丁经过敏感信息过滤。</p>
            {!!review.directories?.length && <p className="break-all">本次核对目标 · {review.directories.join('、')}。只比较可见净差异和自报路径，无法证明代理没有改动其他文件。</p>}
            {!!review.outside_claims?.length && <p role="alert" className="break-all">目标目录外且未匹配的自报路径 · {review.outside_claims.join('、')}</p>}
            {review.hidden && <p>部分路径已过滤或超出 200 项展示上限，请在本机检查完整差异。</p>}
            {!!review.unmatched.length && <p>代理自报但未在可见净差异中匹配 · {review.unmatched.join('、')}</p>}
            {!review.changes.length && <p>没有可展示的文件差异</p>}
            <ul className="max-h-80 space-y-2 overflow-auto">
              {review.changes.map(item => <li key={item.path} className="border-b border-hairline-soft pb-2">
                <div className="flex flex-wrap items-center gap-2">
                  <span>{changeKinds[item.kind]} · {item.reported ? '已报告' : '代理未列出'}</span>
                  {item.outside && <strong>目标目录外</strong>}
                  <code className="min-w-0 flex-1 break-all">{item.path}</code>
                  {item.readable ? <button type="button" className="ui-btn ui-btn-sm"
                    aria-expanded={patch?.file === item.path}
                    onClick={() => patch?.file === item.path ? setPatch(undefined) : void verify('patch', item.path)}>
                    {patch?.file === item.path ? '收起差异' : '查看差异'}
                  </button> : <span className="text-xs text-muted">请在本机核对文件类型</span>}
                </div>
                {patch?.file === item.path && (patch.unavailable ? <p>{patch.unavailable}</p> :
                  <pre className="mt-2 max-h-56 overflow-auto whitespace-pre-wrap break-all bg-surface-sunken p-2 text-xs">{patch.patch}</pre>)}
              </li>)}
            </ul>
            {review.changes.some(item => item.outside) && <p role="alert">发现目标目录外的已提交改动，请先核实对应提交和改动原因。</p>}
            <p>本机范围共 {review.commits.length} 个提交。只勾选已人工审阅的代理提交。</p>
            {review.commits.length > (review.report.commits?.length ?? 0) && <details>
              <summary className="cursor-pointer">查看代理未列出的本机提交</summary>
              {review.commits.filter(id => !review.report.commits?.includes(id)).map(id => <p key={id} className="break-all font-mono">{id}</p>)}
            </details>}
            {review.report.commits?.map(id => <label key={id} className="block break-all font-mono">
              <input type="checkbox" disabled={template === 'review' || selected.includes('commit:' + id)} checked={picked.includes(id) || selected.includes('commit:' + id)}
                onChange={e => setPicked(e.target.checked ? [...picked, id] : picked.filter(key => key !== id))} /> {id}
            </label>)}
            <button type="button" className="ui-btn" disabled={template === 'review' || !picked.length}
              onClick={() => void verify('selection')}>复核并加入任务编辑框，稍后保存</button>
          </div>}
        </>}
      </>}
      {busy && <p role="status">正在核对当前资料…</p>}
    </fieldset>
  </Dialog>
}
