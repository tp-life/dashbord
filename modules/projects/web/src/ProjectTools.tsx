/** 本机项目工具。发布表单只在用户明确确认后发起写请求，历史计划不自动执行。 */
import { useEffect, useState } from 'react'
import { AlertTriangle, Code2, ExternalLink, FolderOpen, Loader2, Tag as TagIcon, TerminalSquare } from 'lucide-react'
import { CAP, useCapability, useLiveEvent, useShell } from './runtime'
import { Dialog, Field } from './runtime'
import { Notice, RowMenu, Segmented, Tag } from './runtime'
import { openApi, relTime, releaseApi, shortSha, type HubProject, type Opener, type ReleaseIntent, type ReleasePlan } from './api'

// 本机打开方式

const OPENER_KEY = 'dashbord.projects.opener'
let openersCache: Promise<Opener[]> | null = null
/** 无参数，返回打开方式列表 Promise。查询失败时回退到空列表。 */
const loadOpeners = () => (openersCache ??= openApi.openers().then((r) => r.openers, () => []))

const OPENER_ICON = { editor: Code2, terminal: TerminalSquare, files: FolderOpen }

/** 无参数，返回本机可用应用、默认选择器和打开操作。查询失败时隐藏入口。 */
export function useOpeners() {
  const { notify } = useShell()
  const [openers, setOpeners] = useState<Opener[]>([])
  useEffect(() => {
    loadOpeners().then(setOpeners)
  }, [])
  /** 无参数，返回已保存的打开方式或首个可用应用，列表为空时返回 undefined。 */
  const preferred = () => {
    const saved = localStorage.getItem(OPENER_KEY)
    return openers.find((o) => o.id === saved) || openers.find((o) => o.kind === 'editor') || openers[0]
  }
  /** 按 projectId（string）、opener（Opener）和可选 path（string）打开项目，无返回值，错误由通知展示。 */
  const open = (projectId: string, opener: Opener, path?: string) => {
    if (opener.kind === 'editor') localStorage.setItem(OPENER_KEY, opener.id)
    openApi.open(projectId, opener.id, path).then(
      () => notify(`已用 ${opener.name} 打开`),
      (e) => notify(e.message, true),
    )
  }
  return { openers, preferred, open }
}

/** 根据 project（HubProject）返回打开按钮或空元素，没有可用方式时不显示。 */
export function OpenButton({ project }: { project: HubProject }) {
  const { openers, preferred, open } = useOpeners()
  if (openers.length === 0) return null
  const main = preferred()!
  const Icon = OPENER_ICON[main.kind]
  return (
    <span className="inline-flex items-center">
      <button type="button" className="ui-btn rounded-r-none" onClick={() => open(project.id, main)} title={`用 ${main.name} 打开项目目录`}>
        <Icon className="h-3.5 w-3.5" />
        {main.name}
      </button>
      <span className="-ml-px">
        <RowMenu
          label="用其它程序打开"
          items={openers.map((o) => ({ label: o.name, icon: OPENER_ICON[o.kind], onClick: () => open(project.id, o) }))}
        />
      </span>
    </span>
  )
}

// 版本计划与续办

/**
 * 根据 project（HubProject）展示版本预览，onClose、onDone（无参回调）分别通知关闭和成功。
 * 返回对话框元素。失败保留版本、完整提交及已完成步骤，用户可显式重新核对。
 */
export function ReleaseDialog({ project, onClose, onDone }: { project: HubProject; onClose: () => void; onDone: () => void }) {
  const { notify } = useShell()
  const capability = useCapability(CAP.projectScripts)
  const [sha, setSha] = useState('')
  const [plan, setPlan] = useState<ReleasePlan | null>(null)
  const [err, setErr] = useState('')
  const [version, setVersion] = useState('')
  const [notes, setNotes] = useState('')
  const [push, setPush] = useState(true)
  const [ghRelease, setGhRelease] = useState(false)
  const [draft, setDraft] = useState(false)
  const [prerelease, setPrerelease] = useState<boolean | null>(null)
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<{ ok: boolean; steps: string[]; error?: string; url?: string } | null>(null)

  // 首次读取默认值。组件卸载后丢弃迟到的响应，避免把旧项目内容带到新的发布请求。
  useEffect(() => {
    let active = true
    releaseApi.plan(project.id).then(
      (p) => {
        if (!active) return
        setPlan(p)
        setVersion(p.suggested)
        setSha(p.head_sha || '')
        setNotes(p.changelog)
        setPush(!!p.remote && !p.push_error)
        // 自动工作流可能自行创建平台版本，默认避免同时启动两条发布路径。
        setGhRelease(!!p.can_release && p.tag_workflows.length === 0)
      },
      (e) => { if (active) setErr(e.message) },
    )
    return () => { active = false }
  }, [project.id])

  // 同步和重连只刷新候选，保留正在核对的提交、账号和说明。刷新失败时沿用原预览，提交时服务端会再次核验。
  useLiveEvent((event) => {
    if (!plan || (event.type !== 'projects.changed' && event.type !== 'reset')) return
    void releaseApi.plan(project.id).then(
      (fresh) => setPlan((old) => old && { ...old, history: fresh.history }),
      () => setErr('历史计划刷新失败，请重新打开发布窗口核对'),
    )
  })

  /** 载入 saved（ReleaseIntent）只更新表单，无返回值。不同仓库的历史计划不可直接复用。 */
  const loadSaved = (saved: ReleaseIntent) => {
    if (!plan?.target || saved.target !== plan.target || busy) return
    setVersion(saved.version)
    setSha(saved.sha)
    setNotes(saved.notes)
    setPush(saved.push)
    setGhRelease(saved.create_release)
    setDraft(saved.draft)
    setPrerelease(saved.prerelease)
    setResult(null)
  }

  const level = plan && (Object.entries(plan.suggestions).find(([, v]) => v === version)?.[0] as 'patch' | 'minor' | 'major' | undefined)
  const validVersion = /^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$/.test(version)
  const existing = plan?.tags.find((t) => t.name === version)
  const conflict = !!existing && existing.sha !== sha
  const validSHA = /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(sha)
  // 构建元数据也允许连字符，仅用加号之前的预发布段推断默认值。重载计划时保留用户已经确认的选项。
  const isPreview = prerelease ?? version.split('+')[0].includes('-')
  const canRelease = !!plan?.can_release
  const platformName = plan?.provider_label || '平台'
  const history = plan?.history?.filter((entry) => entry.target === plan.target) || []
  const disabled = !capability.available || !plan?.source_key || !plan.head_sha || !plan.target || busy || !validVersion || !validSHA || conflict ||
    (push && (!!plan.push_error || (ghRelease && !canRelease)))

  /** 无参数，返回 Promise<void>。结果未知时保留既有步骤，只有服务端明确确认完成才通知成功。 */
  const submit = async () => {
    if (disabled || !plan?.source_key || !plan.head_sha || !plan.target) return
    setBusy(true)
    try {
      const r = await releaseApi.create(project.id, {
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
      })
      setResult({ ok: !!r.ok, steps: r.steps || [], error: r.error, url: r.release_url })
      if (r.ok) {
        notify(push && ghRelease ? (draft ? '已核实平台草稿' : `已发布 ${version}`) : `已核实标签 ${version}`)
        onDone()
      }
    } catch (e: any) {
      setResult({ ok: false, steps: result?.steps || [], error: e.message })
    } finally {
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
            <button type="button" className="ui-btn ui-btn-primary" disabled={disabled} onClick={submit}>
              {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <TagIcon className="h-3.5 w-3.5" />}
              {result || existing ? `核对并续办 ${version}` : push ? `创建并推送 ${version}` : `创建标签 ${version}`}
            </button>
          </>
        )
      }
    >
      {err && <Notice tone="error">{err}</Notice>}
      {!capability.available && <Notice tone="warn">{capability.reason || '当前设备不允许发布'}</Notice>}
      {plan && !plan.source_key && <Notice tone="warn">服务端尚不支持固定提交，请升级后再发布。</Notice>}
      {plan && !result?.ok && (
        <div className="space-y-1 break-all text-[12px] text-muted">
          <div>目标提交 <span className="font-mono text-foreground">{sha}</span></div>
          <div>{push ? `推送至 ${plan.remote} · ${plan.destination || '本机配置的远端'}` : '仅在本机创建标签'}{push && ghRelease && ` · ${platformName} ${draft ? '草稿' : 'Release'}`}</div>
        </div>
      )}
      {!plan && !err && <div className="text-[13px] text-muted">分析提交…</div>}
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
        <fieldset disabled={busy} className="min-w-0 space-y-4">
          {history.length > 0 && (
            <Field label="历史计划" hint="选择后只填入表单。请核对目标与说明后再确认。">
              <select className="ui-input" value="" onChange={(e) => loadSaved(history[Number(e.target.value)])}>
                <option disabled value="">选择已确认的计划…</option>
                {history.map((entry, index) => (
                  <option key={index} value={index}>{entry.version} · {shortSha(entry.sha)} · {entry.create_release ? entry.draft ? '草稿' : 'Release' : entry.push ? '推送标签' : '本地标签'} · {entry.notes.slice(0, 36)}</option>
                ))}
              </select>
            </Field>
          )}
          <Field label="完整提交 SHA" hint={sha !== plan.head_sha ? '目标与当前 HEAD 不同，自动生成的说明基于 HEAD，请核对变更范围。' : '默认使用打开窗口时的 HEAD。'}>
            <input className="ui-input font-mono" value={sha} onChange={(e) => setSha(e.target.value.trim().toLowerCase())} />
          </Field>
          {!validSHA && <Notice tone="warn">请输入 40 或 64 位完整提交 SHA。</Notice>}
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
              hint={plan.last_tag ? `上一个标签 ${plan.last_tag}，之后有 ${plan.commits} 个提交` : `还没有标签，共 ${plan.commits} 个提交`}
            >
              <input className="ui-input font-mono" value={version} onChange={(e) => { setVersion(e.target.value.trim()); setPrerelease(null) }} />
            </Field>
            <Field label="升级">
              <Segmented
                options={[
                  { value: 'patch', label: `修订 ${plan.suggestions.patch}` },
                  { value: 'minor', label: `次版本 ${plan.suggestions.minor}` },
                  { value: 'major', label: `主版本 ${plan.suggestions.major}` },
                ]}
                value={level || ('' as any)}
                onChange={(l) => { setVersion(plan.suggestions[l as 'patch' | 'minor' | 'major']); setPrerelease(null) }}
              />
            </Field>
          </div>
          {!validVersion && <div className="text-[12px] text-tone-error">格式应为 v1.2.3，可带 -beta.1 之类后缀</div>}
          {existing && <Notice tone={conflict ? 'error' : 'warn'}>{conflict
            ? `本地标签已指向 ${existing.sha}，不能移动到其他提交。`
            : '本地标签已指向该提交，续办将保留原标签及说明。'}</Notice>}
          {level && level === plan.level && plan.commits > 0 && (
            <div className="-mt-2 text-[12px] text-muted">
              按提交推荐：{plan.level === 'major' ? '有不兼容变更' : plan.level === 'minor' ? '有新功能' : '只有修复和其它改动'}
            </div>
          )}
          <Field label="更新说明" hint="从提交信息生成（识别 feat / fix / 新增 / 修复 等前缀），用于新标签和平台 Release">
            <textarea className="ui-textarea h-56 font-mono text-[12px] leading-relaxed" value={notes} onChange={(e) => setNotes(e.target.value)} />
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
