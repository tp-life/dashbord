import { useEffect, useState } from 'react'
import { ExternalLink, Loader2, Plus, Trash2, X } from 'lucide-react'
import { useShell } from '../../shell/context'
import { Dialog, Field } from '../../ui/forms'
import { projectsApi, remoteApi, type GitAccount, type HubProject, type ProjectLink } from './api'

export function ProjectMetaDialog({
  project,
  suggestedTags = [],
  onClose,
  onSaved,
}: {
  project: HubProject
  suggestedTags?: string[]
  onClose: () => void
  onSaved: (p: HubProject) => void
}) {
  const { notify } = useShell()
  const [name, setName] = useState(project.name)
  const [description, setDescription] = useState(project.description || '')
  const [defaultBranch, setDefaultBranch] = useState(project.default_branch || '')
  const [gitAccountId, setGitAccountId] = useState(project.git_account_id || '')
  const [tags, setTags] = useState<string[]>(project.tags || [])
  const [tagInput, setTagInput] = useState('')
  const [links, setLinks] = useState<ProjectLink[]>(project.links?.length ? project.links : [])
  const [accounts, setAccounts] = useState<GitAccount[]>([])
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  useEffect(() => {
    remoteApi.accounts().then((r) => setAccounts(r || []), () => {})
  }, [])

  const addTag = (raw: string) => {
    const t = raw.trim()
    if (!t || tags.includes(t)) {
      setTagInput('')
      return
    }
    setTags([...tags, t])
    setTagInput('')
  }

  const removeTag = (t: string) => setTags(tags.filter((x) => x !== t))

  const updateLink = (idx: number, patch: Partial<ProjectLink>) =>
    setLinks(links.map((l, i) => (i === idx ? { ...l, ...patch } : l)))

  const save = async () => {
    if (!name.trim()) {
      setErr('项目名称不能为空')
      return
    }
    setBusy(true)
    setErr('')
    try {
      const nextTags = tagInput.trim() && !tags.includes(tagInput.trim()) ? [...tags, tagInput.trim()] : tags
      const cleanLinks = links
        .map((l) => ({ label: l.label.trim(), url: l.url.trim() }))
        .filter((l) => l.url !== '')
      const updated = await projectsApi.meta(project.id, {
        name: name.trim(),
        description: description.trim(),
        default_branch: defaultBranch.trim(),
        git_account_id: gitAccountId,
        tags: nextTags,
        links: cleanLinks,
      })
      notify('已更新项目信息')
      onSaved(updated)
    } catch (e: any) {
      setErr(e.message || '保存失败')
    } finally {
      setBusy(false)
    }
  }

  const unusedSuggestions = suggestedTags.filter((t) => !tags.includes(t))

  return (
    <Dialog
      title={`编辑项目信息 · ${project.name}`}
      description="修改名称、简介、标签、默认分支、关联 Git 账号与常用链接（自动跨端同步）。"
      onClose={onClose}
      wide
      footer={
        <>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={busy} onClick={() => void save()}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存
          </button>
        </>
      }
    >
      <div className="space-y-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="项目名称">
            <input className="ui-input" value={name} onChange={(e) => setName(e.target.value)} placeholder="项目名称" />
          </Field>
          <Field label="默认分支" hint="用于发布提醒、README 链接和 CI 默认分支">
            <input className="ui-input font-mono" value={defaultBranch} onChange={(e) => setDefaultBranch(e.target.value)} placeholder="main" />
          </Field>
        </div>

        <Field label="项目简介">
          <textarea
            className="ui-textarea"
            rows={2}
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            placeholder="一句话说明项目用途、架构或负责人"
          />
        </Field>

        <Field label="关联 Git 平台账号" hint="用于私有仓库认证、PR/Issue 与 CI 通信">
          <select className="ui-select" value={gitAccountId} onChange={(e) => setGitAccountId(e.target.value)}>
            <option value="">自动识别（默认 GitHub 或本机 SSH）</option>
            {accounts.map((a) => (
              <option key={a.id} value={a.id}>
                {a.name}（{a.provider}
                {a.username ? ` · @${a.username}` : ''}）
              </option>
            ))}
          </select>
        </Field>

        <Field label="标签" hint="按回车添加标签，方便在「全部项目」中筛选">
          <div className="space-y-2">
            <div className="flex flex-wrap items-center gap-1.5">
              {tags.map((t) => (
                <span key={t} className="inline-flex items-center gap-1 rounded-full border border-hairline bg-surface px-2.5 py-0.5 text-[12px] text-ink">
                  {t}
                  <button type="button" className="text-muted hover:text-tone-error" onClick={() => removeTag(t)} aria-label={`移除标签 ${t}`}>
                    <X className="h-3 w-3" />
                  </button>
                </span>
              ))}
              <input
                className="ui-input h-8 min-w-[140px] flex-1"
                value={tagInput}
                onChange={(e) => setTagInput(e.target.value)}
                onKeyDown={(e) => {
                  if ((e.key === 'Enter' || e.key === ',') && !e.nativeEvent.isComposing) {
                    e.preventDefault()
                    addTag(tagInput)
                  }
                }}
                placeholder="输入标签回车添加，如 后端 / 核心"
              />
            </div>
            {unusedSuggestions.length > 0 && (
              <div className="flex flex-wrap items-center gap-1.5 text-[11.5px] text-muted">
                <span>已有标签：</span>
                {unusedSuggestions.slice(0, 12).map((t) => (
                  <button
                    key={t}
                    type="button"
                    onClick={() => addTag(t)}
                    className="rounded-full border border-dashed border-hairline px-2 py-0.5 text-muted hover:border-primary hover:text-ink"
                  >
                    + {t}
                  </button>
                ))}
              </div>
            )}
          </div>
        </Field>

        <Field
          label="常用外部链接"
          hint="如测试环境、线上地址、接口文档、原型、监控面板等"
        >
          <div className="space-y-2">
            {links.map((l, idx) => (
              <div key={idx} className="flex flex-wrap items-center gap-2 sm:flex-nowrap">
                <input
                  className="ui-input min-w-[110px] sm:w-36 sm:flex-none"
                  placeholder="名称，如 测试站"
                  value={l.label}
                  onChange={(e) => updateLink(idx, { label: e.target.value })}
                />
                <input
                  className="ui-input min-w-[180px] flex-1 font-mono text-[12.5px]"
                  placeholder="https://staging.example.com"
                  value={l.url}
                  onChange={(e) => updateLink(idx, { url: e.target.value })}
                />
                {l.url.trim() && (
                  <a
                    href={/^https?:\/\//i.test(l.url.trim()) ? l.url.trim() : `https://${l.url.trim()}`}
                    target="_blank"
                    rel="noreferrer"
                    className="ui-btn ui-btn-ghost h-8 px-2"
                    title="打开测试"
                  >
                    <ExternalLink className="h-3.5 w-3.5" />
                  </a>
                )}
                <button
                  type="button"
                  className="ui-btn ui-btn-ghost h-8 px-2"
                  onClick={() => setLinks(links.filter((_, i) => i !== idx))}
                  title="删除"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            ))}
            <button
              type="button"
              className="ui-btn h-8 text-[12px]"
              onClick={() => setLinks([...links, { label: '', url: '' }])}
            >
              <Plus className="h-3.5 w-3.5" /> 添加常用链接
            </button>
          </div>
        </Field>

        {err && <div className="text-[12px] text-tone-error">{err}</div>}
      </div>
    </Dialog>
  )
}
