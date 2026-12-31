/** 本机项目工具。发布表单只在用户明确确认后发起写请求，历史计划不自动执行。 */
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { AlertTriangle, Code2, ExternalLink, FolderOpen, Loader2, Tag as TagIcon, TerminalSquare } from 'lucide-react'
import { CAP, useCapability, useLiveEvent, useSettingsChanged, useShell } from './runtime'
import { useResourceWindow } from './useResourceVisibility'
import { useExecutionScope } from './useExecutionScope'
import { operationId } from './taskRequests'
import { checkReleaseExecution, checkReleaseReceipt, refreshedReleaseProblem, nextPrerelease, resumeProblem, validReleaseVersion } from './releaseIntent'
import { ReleaseRange } from './ReleaseRange'
import { Dialog, Field } from './runtime'
import { Notice, RowMenu, Segmented, Tag } from './runtime'
import { openApi, relTime, releaseApi, shortSha, type HubProject, type Opener, type ReleaseIntent, type ReleasePlan } from './api'

// 本机打开方式

const OPENER_KEY = 'dashbord.projects.opener'
const OPENER_ICON = { editor: Code2, terminal: TerminalSquare, files: FolderOpen }

/**
 * 无参数，返回应用列表、默认应用选择器和显式打开操作。切回页面时重新核对宿主能力，
 * 失败仅隐藏入口。设备偏好读取失败或存储已满均不影响本次操作，用户手势以外绝不自动重试。
 */
export function useOpeners() {
  const { notify } = useShell()
  const [openers, setOpeners] = useState<Opener[]>([])
  const [busy, setBusy] = useState(false)
  const sending = useRef(false)
  useEffect(() => {
    let seq = 0
    /** 无参数、无返回值。只接受最后发起的探测，离开组件后拒绝所有迟到的应用清单。 */
    function refresh() {
      const request = ++seq
      openApi.openers().then(
        data => { if (seq === request) setOpeners(data.display ? data.openers : []) },
        () => { if (seq === request) setOpeners([]) },
      )
    }
    refresh()
    window.addEventListener('focus', refresh)
    return () => {
      seq++
      window.removeEventListener('focus', refresh)
    }
  }, [])
  /** 无参数，返回仍可用的上次选择、默认编辑器或首个程序。存储被禁用或没有候选时安全降级。 */
  function preferred() {
    let saved: string | null = null
    try {
      saved = localStorage.getItem(OPENER_KEY)
    } catch { /* 浏览器策略不允许读取本机偏好。 */ }
    return openers.find(o => o.id === saved) || openers.find(o => o.kind === 'editor') || openers[0]
  }
  /** 接收项目标识、应用、可选相对路径和本机绑定基线，返回 Promise<void>。同一窗口等待回执时禁止重复启动。 */
  async function open(projectId: string, opener: Opener, path?: string, expectedDir?: string) {
    if (sending.current) return
    sending.current = true
    setBusy(true)
    try {
      // 终端需要独立的服务端批准。取消后不能落入普通打开分支。
      if (opener.kind === 'terminal') {
        if (!await openApi.terminal(projectId, expectedDir, path)) return
      } else await openApi.open(projectId, opener.id, path, expectedDir)
      if (opener.kind === 'editor') {
        try {
          localStorage.setItem(OPENER_KEY, opener.id)
        } catch { /* 本次已成功，不能因写入偏好失败而诱导重复启动。 */ }
      }
      notify('已用 ' + opener.name + ' 打开')
    } catch (error) {
      notify(error instanceof Error ? error.message : '启动结果未确认，请检查工作台所在设备。', true)
    } finally {
      sending.current = false
      setBusy(false)
    }
  }
  return { openers, preferred, open, busy }
}

/** 根据 project（已核对路径的项目）返回显式打开按钮或空元素。提交只传当前绑定作为比较基线，路径变化由宿主拒绝。 */
export function OpenButton({ project }: { project: HubProject }) {
  const { openers, preferred, open, busy } = useOpeners()
  const main = preferred()
  if (!main || !project.local_dir) return null
  const Icon = OPENER_ICON[main.kind]
  /** 接收 opener（应用候选），无返回值。只从点击事件调用，宿主复核错误由打开操作提示。 */
  function launch(opener: Opener) {
    void open(project.id, opener, undefined, project.local_dir)
  }
  return (
    <span className="inline-flex items-center">
      <button type="button" className="ui-btn rounded-r-none" disabled={busy} onClick={() => launch(main)}
        title={'在工作台所在设备用 ' + main.name + ' 打开 ' + project.local_dir}>
        <Icon className="h-3.5 w-3.5" />
        {busy ? '正在打开…' : main.name}
      </button>
      <span className="-ml-px">
        <RowMenu label="用其它程序打开"
          items={openers.map(o => ({ label: o.name, icon: OPENER_ICON[o.kind], onClick: () => launch(o) }))} />
      </span>
    </span>
  )
}

// 版本计划与续办

/**
 * 根据 project（HubProject）展示版本预览，initial（可选 ReleaseIntent）指定待核对的计划，onClose、onDone（无参回调）分别通知关闭和成功。
 * 返回对话框元素。失败保留版本、完整提交及已完成步骤，用户可显式重新核对。
 */
export function ReleaseDialog({ project, initial, onClose, onDone }: { project: HubProject; initial?: ReleaseIntent; onClose: () => void; onDone: () => void }) {
  const { notify } = useShell()
  const capability = useCapability(CAP.projectScripts)
  const page = useResourceWindow()
  const binding = JSON.stringify([project.id, project.local_dir, project.repo_remote, project.github_repo, project.git_account_id])
  const sameBinding = useExecutionScope(binding, capability.available && !project.archived)
  // 设置通知可能早于下一次渲染。授权代次只在本机窗口有效，不能随着版本计划同步或备份。
  const authorization = useRef(0)
  const [verified, setVerified] = useState(-1)
  const baseline = useRef<ReleasePlan | null>(null)
  const selected = useRef<ReleaseIntent | undefined>(initial)
  const sending = useRef(false)
  const [refresh, setRefresh] = useState(0)
  const [checking, setChecking] = useState(true)
  const [readError, setReadError] = useState('')
  const [sha, setSha] = useState('')
  const [plan, setPlan] = useState<ReleasePlan | null>(null)
  const [err, setErr] = useState('')
  const [version, setVersion] = useState('')
  const [notes, setNotes] = useState('')
  const [notesSHA, setNotesSHA] = useState('')
  const [draftRevision, setDraftRevision] = useState(0)
  const [push, setPush] = useState(true)
  const [ghRelease, setGhRelease] = useState(false)
  const [draft, setDraft] = useState(false)
  const [prerelease, setPrerelease] = useState<boolean | null>(null)
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<{ ok: boolean; steps: string[]; error?: string; url?: string } | null>(null)

  /** 接收 saved（ReleaseIntent）和 preview（ReleasePlan），仅填入匹配的计划。返回是否载入成功，目标或选项失效时提示原因。 */
  const loadSaved = (saved: ReleaseIntent, preview: ReleasePlan) => {
    const problem = resumeProblem(saved, preview)
    setErr(problem)
    if (problem) return false
    selected.current = saved
    setVersion(saved.version)
    setSha(saved.sha)
    setNotes(saved.notes)
    setNotesSHA(saved.sha)
    setDraftRevision(value => value + 1)
    setPush(saved.push)
    setGhRelease(saved.create_release)
    setDraft(saved.draft)
    setPrerelease(saved.prerelease)
    setResult(null)
    return true
  }

  /** 无参数或返回值。立即关停旧预览的确认入口，合并同一轮刷新，写入期间由结束后的读取接管。 */
  function reload() {
    setChecking(true)
    setRefresh(value => value + 1)
  }
  /** 无参数、无返回值。账号或权限重置时立即作废在途回执，恢复相同配置也必须重新读取。 */
  function revoke() {
    authorization.current++
    reload()
  }
  useSettingsChanged('git', revoke)
  useLiveEvent(event => {
    // 保存本身也会产生项目更新，只刷新预览，避免误把正常写入的回执作废。
    if (event.type === 'projects.changed') reload()
    if (event.type === 'features.changed' || event.type === 'reset') revoke()
  })

  // 只有初次成功读取才填入默认值。窗口恢复、重连或账号变动只刷新同一来源的候选，不能改变用户已编辑的目标。
  useLayoutEffect(() => {
    if (!page.visibility || busy || result?.ok || !sameBinding()) return
    const generation = authorization.current
    const ctl = new AbortController()
    setChecking(true)
    /** 无参数，返回 Promise<void>。读失败保留草稿并阻断提交，已失效窗口不接收前一轮的成功或错误。 */
    async function read() {
      try {
        const fresh = await releaseApi.plan(project.id, ctl.signal)
        if (ctl.signal.aborted || !page.isCurrent() || generation !== authorization.current) return
        if (baseline.current) {
          const problem = refreshedReleaseProblem(baseline.current, fresh, selected.current)
          if (problem) throw new Error(problem)
        } else {
          if (initial) {
            if (!loadSaved(initial, fresh)) {
              setReadError('无法载入原计划，请重新核对或返回发布中心。')
              return
            }
          } else {
            setVersion(fresh.suggested)
            setSha(fresh.head_sha || '')
            setNotes(fresh.changelog)
            setNotesSHA(fresh.head_sha || '')
            setPush(!!fresh.remote && !fresh.push_error)
            // 自动工作流可能自行创建平台版本，默认避免同时启动两条发布路径。
            setGhRelease(!!fresh.can_release && fresh.tag_workflows.length === 0)
          }
          baseline.current = fresh
        }
        setPlan(fresh)
        setVerified(generation)
        setReadError('')
      } catch (error: any) {
        if (!ctl.signal.aborted && page.isCurrent()) setReadError(error.message || '预览读取失败，请重新核对')
      } finally {
        if (!ctl.signal.aborted && page.isCurrent()) setChecking(false)
      }
    }
    void read()
    return () => ctl.abort()
  }, [binding, capability.available, project.archived, initial, refresh, page.visibility, busy, result?.ok])

  // 缺失历史或升级进位超出标签长度时只保留可执行的建议，手写输入始终可用。
  const upgrades = plan ? ([
    { value: 'patch', label: '修订' },
    { value: 'minor', label: '次版本' },
    { value: 'major', label: '主版本' },
  ] as const).filter(item => !!plan.suggestions[item.value])
    .map(item => ({ value: item.value, label: item.label + ' ' + plan.suggestions[item.value] })) : []
  const level = upgrades.find(item => plan?.suggestions[item.value] === version)?.value
  const validVersion = validReleaseVersion(version)
  const candidate = nextPrerelease(version)
  const staleNotes = !!notes.trim() && notesSHA !== sha
  const existing = plan?.tags.find((t) => t.name === version)
  const conflict = !!existing && existing.sha !== sha
  const planConflict = plan?.history?.some(item => item.target === plan.target && item.version === version && item.sha !== sha)
  const validSHA = /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(sha)
  // 构建元数据也允许连字符，仅用加号之前的预发布段推断默认值。重载计划时保留用户已经确认的选项。
  const isPreview = prerelease ?? version.split('+')[0].includes('-')
  const canRelease = !!plan?.can_release
  const platformName = plan?.provider_label || '平台'
  const history = plan?.history?.filter((entry) => entry.target === plan.target) || []
  const blocked = !page.visibility || project.archived || checking || !!readError
  const disabled = blocked || !capability.available || !plan?.source_key || !plan.head_sha || !plan.target || busy || staleNotes || !validVersion || !validSHA || conflict || planConflict ||
    (push && (!!plan.push_error || (ghRelease && !canRelease)))

  /** 接收 saveOnly（是否仅登记计划），返回 Promise<void>。保存和执行使用不同端点，超时或失败均保留输入，禁止自动重试。 */
  const submit = async (saveOnly: boolean) => {
    /** 无参数，返回已核对的预览与本次授权是否仍匹配。窗口、项目绑定或凭据变化均返回假。 */
    const current = () => page.isCurrent() && sameBinding() && verified === authorization.current
    if (disabled || sending.current || !current() || !plan?.source_key || !plan.head_sha || !plan.target) return
    sending.current = true
    setErr('')
    setBusy(true)
    try {
      // 同一标签可以再次确认不同说明或草稿选项。每次显式点击分配新请求号，迟到的上次响应不能关闭窗口。
      const input = {
        request_id: operationId(),
        version,
        notes,
        push,
        source_key: plan.source_key,
        head_sha: plan.head_sha,
        target: plan.target,
        sha,
        create_release: push && ghRelease,
        draft: push && ghRelease && draft && plan.provider !== 'gitlab',
        prerelease: push && ghRelease && isPreview && plan.provider !== 'gitlab',
      }
      // 独立保存请求即使发给旧服务端，也不能被解释成已确认执行。
      if (saveOnly) {
        const receipt = await releaseApi.save(project.id, input)
        if (!current()) return
        checkReleaseReceipt(project.id, input, receipt, receipt.id)
        notify('版本计划已保存，未创建标签或推送')
        onDone()
        onClose()
        return
      }
      const r = await releaseApi.create(project.id, input)
      if (!current()) return
      checkReleaseExecution(project.id, input, r)
      setResult({ ok: r.ok, steps: r.steps, error: r.error, url: r.release_url })
      if (r.ok) {
        notify(input.create_release ? (input.draft ? '已核实平台草稿' : input.prerelease ? `已核实预发布 ${version}` : `已发布 ${version}`) : `已核实标签 ${version}`)
        onDone()
      }
    } catch (e: any) {
      if (!current()) return
      if (saveOnly) setErr(e.message || '计划保存结果未知，请刷新核对')
      else setResult({ ok: false, steps: result?.steps || [], error: e.message || '发布结果未知，请刷新核对' })
    } finally {
      // 已发出的请求可能已经写入。跨窗口只提示核对，既不宣告成功也不自动重发。
      if (!current()) setErr('操作期间窗口、仓库或授权已变化，请到发布中心核对最新进度。')
      sending.current = false
      setBusy(false)
    }
  }

  return (
    <Dialog
      title="版本发布"
      description="按指定提交创建或核对标签。确认后的计划随项目同步，续办时会重新检查本机和远端。"
      onClose={onClose}
      wide="xl"
      footer={
        result?.ok ? (
          <button type="button" className="ui-btn ui-btn-primary" onClick={onClose}>
            完成
          </button>
        ) : (
          <>
            <button type="button" className="ui-btn" onClick={onClose}>
              取消
            </button>
            {result && <button type="button" className="ui-btn" disabled={busy} onClick={() => setResult(null)}>返回编辑</button>}
            {!result && <button type="button" className="ui-btn" disabled={disabled} onClick={() => void submit(true)}>仅保存计划</button>}
            <button type="button" className="ui-btn ui-btn-primary" disabled={disabled} onClick={() => void submit(false)}>
              {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <TagIcon className="h-3.5 w-3.5" />}
              {result || existing ? `核对并续办 ${version}` : push ? `创建并推送 ${version}` : `创建标签 ${version}`}
            </button>
          </>
        )
      }
    >
      {err && <Notice tone="error">{err}</Notice>}
      {project.archived && <Notice tone="warn">项目已归档，暂时不能保存计划或发布版本。</Notice>}
      {!capability.available && <Notice tone="warn">{capability.reason || '当前设备不允许发布'}</Notice>}
      {plan && !plan.source_key && <Notice tone="warn">服务端尚不支持固定提交，请升级后再发布。</Notice>}
      {plan && !result?.ok && (
        <div className="space-y-1 break-all text-[12px] text-muted">
          <div>目标提交 <span className="font-mono text-foreground">{sha}</span></div>
          <div>{push ? `推送至 ${plan.remote} · ${plan.destination || '本机配置的远端'}` : '仅在本机创建标签'}{push && ghRelease && ` · ${platformName} ${draft ? '草稿' : 'Release'}`}</div>
        </div>
      )}
      {checking && !busy && !result?.ok && capability.available && !project.archived && <div className="text-[13px] text-muted">正在核对仓库和提交…</div>}
      {readError && <Notice tone="error">{readError}
        <button type="button" className="ui-btn ml-2" disabled={checking} onClick={reload}>重新核对</button>
      </Notice>}
      {result && (
        <Notice tone={result.ok ? 'ok' : 'error'}>
          {result.steps.map((s) => (
            <div key={s}>✓ {s}</div>
          ))}
          {result.error && <div>{result.error}</div>}
          {result.url && (
            <a className="mt-1 inline-flex items-center gap-1 text-tone-info hover:underline" href={result.url} target="_blank" rel="noreferrer">
              <ExternalLink className="h-3.5 w-3.5" /> 查看 {platformName} Release
            </a>
          )}
        </Notice>
      )}
      {plan && !result && (
        <fieldset disabled={busy || blocked} className="min-w-0 space-y-4">
          {history.length > 0 && (
            <Field label="历史计划" hint="选择后只填入表单。请核对目标与说明后再确认。">
              <select className="ui-input" value="" onChange={(e) => loadSaved(history[Number(e.target.value)], plan)}>
                <option disabled value="">选择已确认的计划…</option>
                {history.map((entry, index) => (
                  <option key={index} value={index}>{entry.version} · {shortSha(entry.sha)} · {entry.create_release ? entry.draft ? '草稿' : 'Release' : entry.push ? '推送标签' : '本地标签'} · {entry.notes.slice(0, 36)}</option>
                ))}
              </select>
            </Field>
          )}
          <Field label="完整提交 SHA" hint={sha !== plan.head_sha ? '目标与当前 HEAD 不同，请按目标提交核对说明。' : '默认使用打开窗口时的 HEAD。'}>
            <input className="ui-input font-mono" value={sha} onChange={(e) => setSha(e.target.value.trim().toLowerCase())} />
          </Field>
          {!validSHA && <Notice tone="warn">请输入 40 或 64 位完整提交 SHA。</Notice>}
          {plan.range_warning && <Notice tone="warn">HEAD 的默认说明未生成。{plan.range_warning}。仍可填写说明或核对已有计划。</Notice>}
          {validSHA && staleNotes && <Notice tone="warn">
            现有说明来自另一提交。请重新生成，或核对后保留当前文字。
            <button type="button" className="ui-btn ml-2" onClick={() => setNotesSHA(sha)}>已核对，保留说明</button>
          </Notice>}
          {validSHA && !!page.visibility && !readError && <ReleaseRange key={draftRevision + '/' + sha} project={project.id} plan={plan} sha={sha}
            apply={text => { setNotes(text); setNotesSHA(sha) }} />}
          {planConflict && <Notice tone="warn">该仓库的同名计划指向其他提交，请更换版本号。</Notice>}
          {plan.push_error && <Notice tone="warn">{plan.push_error}</Notice>}
          {(plan.dirty || plan.unpushed !== 0 || (plan.default_branch && plan.branch !== plan.default_branch)) && (
            <Notice tone="warn">
              <div className="flex items-start gap-2">
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                <div className="space-y-0.5">
                  {plan.dirty && <div>工作区有未提交的改动，它们不会包含在这个版本里。</div>}
                  {plan.unpushed > 0 && <div>当前分支有 {plan.unpushed} 个提交还没推送；推送标签会把这些提交一起带到远端，但分支本身不会更新。建议先 Push。</div>}
                  {plan.unpushed < 0 && <div>当前分支没有上游分支。</div>}
                  {plan.default_branch && plan.branch !== plan.default_branch && (
                    <div>
                      当前在 <span className="font-mono">{plan.branch || '分离 HEAD'}</span>，不是默认分支 <span className="font-mono">{plan.default_branch}</span>。
                    </div>
                  )}
                </div>
              </div>
            </Notice>
          )}
          <div className="grid gap-4 sm:grid-cols-[1fr_auto]">
            <Field
              label="版本号"
              hint={plan.range_warning ? '请选择版本或手动输入。' : sha !== plan.head_sha ? '下方升级建议以当前 HEAD 为基准，请核对目标版本。' : plan.last_tag ? `上一个标签 ${plan.last_tag}，之后有 ${plan.commits} 个提交` : `还没有标签，共 ${plan.commits} 个提交`}
            >
              <input className="ui-input font-mono" value={version} onChange={(e) => { setVersion(e.target.value.trim()); setPrerelease(null) }} />
            </Field>
            {upgrades.length > 0 && <Field label="升级">
              <Segmented
                options={upgrades}
                value={level || ''}
                onChange={(l) => { setVersion(plan.suggestions[l as 'patch' | 'minor' | 'major']); setPrerelease(null) }}
              />
            </Field>}
          </div>
          {!validVersion && <div className="text-[12px] text-tone-error">格式应为 v1.2.3，可带 -beta.1 之类后缀</div>}
          {candidate && <button type="button" className="ui-btn max-w-full break-all" onClick={() => {
            setVersion(candidate)
            setPrerelease(null)
          }}>使用预发布版本 {candidate}</button>}
          {existing && <Notice tone={conflict ? 'error' : 'warn'}>{conflict
            ? `本地标签已指向 ${existing.sha}，不能移动到其他提交。`
            : '本地标签已指向该提交，续办将保留原标签及说明。'}</Notice>}
          {sha === plan.head_sha && level && level === plan.level && plan.commits > 0 && (
            <div className="-mt-2 text-[12px] text-muted">
              按提交推荐：{plan.level === 'major' ? '有不兼容变更' : plan.level === 'minor' ? '有新功能' : '只有修复和其它改动'}
            </div>
          )}
          <Field label="更新说明" hint="从提交信息生成（识别 feat / fix / 新增 / 修复 等前缀），用于新标签和平台 Release">
            <textarea className="ui-textarea h-56 font-mono text-[12px] leading-relaxed" value={notes} onChange={(e) => {
              // 手动修改不代表已核对另一提交的文字。清空重写或明确保留后再允许保存。
              if (!notes.trim() || !e.target.value.trim()) setNotesSHA(sha)
              setNotes(e.target.value)
            }} />
          </Field>
          <div className="space-y-2 text-[13px]">
            <label className="flex items-center gap-2">
              <input type="checkbox" checked={push} disabled={!!plan.push_error && !push} onChange={(e) => setPush(e.target.checked)} />
              推送标签到 {plan.remote || '远端'}
              {plan.tag_workflows.length > 0 && <span className="text-[12px] text-muted">（会触发 {plan.tag_workflows.join('、')}）</span>}
            </label>
            <label className={`flex items-center gap-2 ${!canRelease || !push ? 'opacity-50' : ''}`}>
              <input type="checkbox" checked={ghRelease && push} disabled={(!canRelease && !ghRelease) || !push} onChange={(e) => setGhRelease(e.target.checked)} />
              创建 {platformName} Release
              {!canRelease ? (
                <span className="text-[12px] text-muted">（需要关联 GitHub / GitLab / Gitea 仓库及账号凭据）</span>
              ) : (
                plan.tag_workflows.length > 0 && <span className="text-[12px] text-tone-warn">（workflow 可能已经会创建 Release，同时勾选会冲突）</span>
              )}
            </label>
            {ghRelease && push && canRelease && plan.provider !== 'gitlab' && (
              <div className="ml-6 flex flex-wrap gap-4">
                <label className="flex items-center gap-2">
                  <input type="checkbox" checked={draft} onChange={(e) => setDraft(e.target.checked)} /> 存为草稿
                </label>
                <label className="flex items-center gap-2">
                  <input type="checkbox" checked={isPreview} onChange={(e) => setPrerelease(e.target.checked)} /> 标记为预发布
                </label>
              </div>
            )}
          </div>
          {plan.tags.length > 0 && (
            <div>
              <div className="mb-1 text-[12px] font-medium text-muted">最近的标签</div>
              <div className="flex flex-wrap gap-1.5">
                {plan.tags.slice(0, 8).map((t) => (
                  <Tag key={t.name} mono title={`${shortSha(t.sha)} · ${t.subject}`}>
                    {t.name} · {relTime(t.at)}
                  </Tag>
                ))}
              </div>
            </div>
          )}
        </fieldset>
      )}
    </Dialog>
  )
}
