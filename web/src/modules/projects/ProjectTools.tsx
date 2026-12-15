import { useEffect, useState } from 'react'
import { AlertTriangle, Code2, ExternalLink, FolderOpen, Loader2, Tag as TagIcon, TerminalSquare } from 'lucide-react'
import { useShell } from '../../shell/context'
import { Dialog, Field } from '../../ui/forms'
import { Notice, RowMenu, Segmented, Tag } from '../../ui/kit'
import { openApi, relTime, releaseApi, shortSha, type HubProject, type Opener, type ReleasePlan } from './api'

// ---------------------------------------------------------------- open with

const OPENER_KEY = 'dashbord.projects.opener'
let openersCache: Promise<Opener[]> | null = null
const loadOpeners = () => (openersCache ??= openApi.openers().then((r) => r.openers, () => []))

const OPENER_ICON = { editor: Code2, terminal: TerminalSquare, files: FolderOpen }

/** Hook for opening a project (or a file in it) with an app on the Dashbord machine. */
export function useOpeners() {
  const { notify } = useShell()
  const [openers, setOpeners] = useState<Opener[]>([])
  useEffect(() => {
    loadOpeners().then(setOpeners)
  }, [])
  const preferred = () => {
    const saved = localStorage.getItem(OPENER_KEY)
    return openers.find((o) => o.id === saved) || openers.find((o) => o.kind === 'editor') || openers[0]
  }
  const open = (projectId: string, opener: Opener, path?: string) => {
    if (opener.kind === 'editor') localStorage.setItem(OPENER_KEY, opener.id)
    openApi.open(projectId, opener.id, path).then(
      () => notify(`已用 ${opener.name} 打开`),
      (e) => notify(e.message, true),
    )
  }
  return { openers, preferred, open }
}

/** Split button: open in the preferred editor, menu for the others. */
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

// ---------------------------------------------------------------- release

export function ReleaseDialog({ project, onClose, onDone }: { project: HubProject; onClose: () => void; onDone: () => void }) {
  const { notify } = useShell()
  const [plan, setPlan] = useState<ReleasePlan | null>(null)
  const [err, setErr] = useState('')
  const [version, setVersion] = useState('')
  const [notes, setNotes] = useState('')
  const [push, setPush] = useState(true)
  const [ghRelease, setGhRelease] = useState(false)
  const [draft, setDraft] = useState(false)
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<{ ok: boolean; steps: string[]; error?: string; url?: string } | null>(null)

  useEffect(() => {
    releaseApi.plan(project.id).then(
      (p) => {
        setPlan(p)
        setVersion(p.suggested)
        setNotes(p.changelog)
        // A tag-triggered workflow usually publishes the release itself.
        setGhRelease(!!(p.can_release || p.github) && p.tag_workflows.length === 0)
      },
      (e) => setErr(e.message),
    )
  }, [project.id])

  const level = plan && (Object.entries(plan.suggestions).find(([, v]) => v === version)?.[0] as 'patch' | 'minor' | 'major' | undefined)
  const validVersion = /^v?\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$/.test(version)
  const exists = plan?.tags.some((t) => t.name === version)
  const canRelease = !!(plan?.can_release || plan?.github)
  const platformName = plan?.provider_label || 'GitHub'

  const submit = async () => {
    setBusy(true)
    try {
      const r = await releaseApi.create(project.id, {
        version,
        notes,
        push,
        github_release: push && ghRelease,
        create_release: push && ghRelease,
        draft,
        prerelease: version.includes('-'),
      })
      setResult({ ok: !!r.ok, steps: r.steps || [], error: r.error, url: r.release_url })
      if (r.ok) {
        notify(`已发布 ${version}`)
        onDone()
      }
    } catch (e: any) {
      setResult({ ok: false, steps: [], error: e.message })
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog
      title="发布新版本"
      description="在当前 HEAD 上创建带说明的标签（annotated tag），可选推送到远端并创建 GitHub / GitLab / Gitea Release。"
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
            <button type="button" className="ui-btn ui-btn-primary" disabled={!plan || busy || !validVersion || exists || !!result} onClick={submit}>
              {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <TagIcon className="h-3.5 w-3.5" />}
              {push ? `创建并推送 ${version}` : `创建标签 ${version}`}
            </button>
          </>
        )
      }
    >
      {err && <Notice tone="error">{err}</Notice>}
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
        <>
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
              <input className="ui-input font-mono" value={version} onChange={(e) => setVersion(e.target.value.trim())} />
            </Field>
            <Field label="升级">
              <Segmented
                options={[
                  { value: 'patch', label: `修订 ${plan.suggestions.patch}` },
                  { value: 'minor', label: `次版本 ${plan.suggestions.minor}` },
                  { value: 'major', label: `主版本 ${plan.suggestions.major}` },
                ]}
                value={level || ('' as any)}
                onChange={(l) => setVersion(plan.suggestions[l as 'patch' | 'minor' | 'major'])}
              />
            </Field>
          </div>
          {!validVersion && <div className="text-[12px] text-tone-error">格式应为 v1.2.3，可带 -beta.1 之类后缀</div>}
          {exists && <div className="text-[12px] text-tone-error">标签 {version} 已存在</div>}
          {level && level === plan.level && plan.commits > 0 && (
            <div className="-mt-2 text-[12px] text-muted">
              按提交推荐：{plan.level === 'major' ? '有不兼容变更' : plan.level === 'minor' ? '有新功能' : '只有修复和其它改动'}
            </div>
          )}
          <Field label="更新说明" hint="从提交信息生成（识别 feat / fix / 新增 / 修复 等前缀），写入标签说明和 GitHub Release">
            <textarea className="ui-textarea h-56 font-mono text-[12px] leading-relaxed" value={notes} onChange={(e) => setNotes(e.target.value)} />
          </Field>
          <div className="space-y-2 text-[13px]">
            <label className="flex items-center gap-2">
              <input type="checkbox" checked={push} onChange={(e) => setPush(e.target.checked)} />
              推送标签到 {plan.remote || '远端'}
              {plan.tag_workflows.length > 0 && <span className="text-[12px] text-muted">（会触发 {plan.tag_workflows.join('、')}）</span>}
            </label>
            <label className={`flex items-center gap-2 ${!canRelease || !push ? 'opacity-50' : ''}`}>
              <input type="checkbox" checked={ghRelease && push} disabled={!canRelease || !push} onChange={(e) => setGhRelease(e.target.checked)} />
              创建 {platformName} Release
              {!canRelease ? (
                <span className="text-[12px] text-muted">（需要关联 GitHub / GitLab / Gitea 仓库及账号凭据）</span>
              ) : (
                plan.tag_workflows.length > 0 && <span className="text-[12px] text-tone-warn">（workflow 可能已经会创建 Release，同时勾选会冲突）</span>
              )}
            </label>
            {ghRelease && push && canRelease && plan.provider !== 'gitlab' && (
              <label className="ml-6 flex items-center gap-2">
                <input type="checkbox" checked={draft} onChange={(e) => setDraft(e.target.checked)} /> 存为草稿
              </label>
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
        </>
      )}
    </Dialog>
  )
}
