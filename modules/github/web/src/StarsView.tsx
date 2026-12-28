import { useCallback, useEffect, useMemo, useState } from 'react'
import { AlertTriangle, BookMarked, Download, ExternalLink, FolderGit2, Loader2, Plus, RefreshCw, Star as StarIcon, StarOff, Tags, X } from 'lucide-react'
import { useSettingsChanged, useShell } from './runtime'
import { Dialog, Drawer, Field, SettingRow, Switch } from './runtime'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, SearchField, Tag, Toolbar } from './runtime'
import { useCapabilityAvailable } from '@workbench/shell'
import { renderMarkdown } from '@workbench/ui/markdown'
import type { CodelabFrontendCapabilities } from '@workbench-modules/codelab/contract'
import type { ProjectsFrontendCapabilities } from '@workbench-modules/projects/contract'
import { getGitHubContext } from './setup'
import { ago, compact, errText, githubApi, type Release, type Star, type StarList, type StarMeta, type StarsResult } from './api'

const PAGE = 100
const YEAR = 365 * 86400
type Sort = 'starred' | 'pushed' | 'stars' | 'name'
type Status = '' | 'untagged' | 'archived' | 'stale'
type Row = Star & { tags: string[]; note: string; watch: boolean }

const SORTS: Record<Sort, (a: Row, b: Row) => number> = {
  starred: (a, b) => b.starred_at - a.starred_at,
  pushed: (a, b) => b.pushed_at - a.pushed_at,
  stars: (a, b) => b.stars - a.stars,
  name: (a, b) => a.full_name.localeCompare(b.full_name),
}

/** Counts values, most frequent first. */
function tally(values: string[]): [string, number][] {
  const n = new Map<string, number>()
  for (const v of values) if (v) n.set(v, (n.get(v) || 0) + 1)
  return [...n].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
}

export function StarsView({ rev }: { rev: number }) {
  const { notify, confirm, openPanelSettings } = useShell()
  const [data, setData] = useState<StarsResult | null>(null)
  const [loadError, setLoadError] = useState('')
  const [refreshing, setRefreshing] = useState(false)
  const [q, setQ] = useState('')
  const [lang, setLang] = useState('')
  const [tag, setTag] = useState('')
  const [status, setStatus] = useState<Status>('')
  const [sort, setSort] = useState<Sort>('starred')
  const [limit, setLimit] = useState(PAGE)
  const [selected, setSelected] = useState<Set<number>>(new Set())
  const [openId, setOpenId] = useState<number | null>(null)
  const [dialog, setDialog] = useState<'' | 'add' | 'tags' | 'lists'>('')

  const load = useCallback(() => {
    githubApi.stars().then(
      (r) => {
        setData(r)
        setLoadError('')
      },
      (e) => setLoadError(errText(e, '加载失败')),
    )
  }, [])
  useEffect(load, [load, rev])

  const refresh = async () => {
    setRefreshing(true)
    try {
      setData(await githubApi.refreshStars())
    } catch (e) {
      notify(errText(e, '刷新失败'), true)
    } finally {
      setRefreshing(false)
    }
  }
  useSettingsChanged('git', () => void refresh())

  const rows = useMemo<Row[]>(() => {
    const meta = new Map<number, StarMeta>((data?.meta || []).map((m) => [m.repo_id, m]))
    return (data?.items || []).map((s) => {
      const m = meta.get(s.repo_id)
      return { ...s, tags: m?.tags || [], note: m?.note || '', watch: m?.watch || false }
    })
  }, [data])
  const langs = useMemo(() => tally(rows.map((r) => r.language)), [rows])
  const tags = useMemo(() => tally(rows.flatMap((r) => r.tags)), [rows])
  const allTags = useMemo(() => tags.map(([t]) => t), [tags])

  const visible = useMemo(() => {
    const terms = q.toLowerCase().split(/\s+/).filter(Boolean)
    const now = Date.now() / 1000
    return rows
      .filter((r) => {
        if (lang && r.language !== lang) return false
        if (tag && !r.tags.includes(tag)) return false
        if (status === 'untagged' && r.tags.length) return false
        if (status === 'archived' && !r.archived) return false
        if (status === 'stale' && (!r.pushed_at || now - r.pushed_at < YEAR)) return false
        if (!terms.length) return true
        const hay = [r.full_name, r.description, r.note, ...(r.topics || []), ...r.tags].join('\n').toLowerCase()
        return terms.every((t) => hay.includes(t))
      })
      .sort(SORTS[sort])
  }, [rows, q, lang, tag, status, sort])
  useEffect(() => setLimit(PAGE), [q, lang, tag, status, sort])

  // Batch actions only ever touch what is visible under the current filter.
  const picked = useMemo(() => visible.filter((r) => selected.has(r.repo_id)), [visible, selected])
  const open = openId === null ? null : rows.find((r) => r.repo_id === openId) || null

  const toggle = (id: number) =>
    setSelected((prev) => {
      const next = new Set(prev)
      if (!next.delete(id)) next.add(id)
      return next
    })

  const unstar = (list: Row[]) =>
    confirm({
      title: list.length === 1 ? `取消 Star「${list[0].full_name}」？` : `取消 ${list.length} 个仓库的 Star？`,
      description: '会在你的 GitHub 账号上取消。标签和备注会保留，重新 Star 后恢复。',
      confirmLabel: '取消 Star',
      danger: true,
      onConfirm: async () => {
        try {
          const r = await githubApi.unstar(list.map((x) => x.repo_id))
          if (r.failed.length) {
            notify(`已取消 ${r.done} 个，${r.failed.length} 个失败：${r.failed.slice(0, 3).map((f) => `${f.full_name}（${f.error}）`).join('；')}`, true)
          } else notify(`已取消 ${r.done} 个 Star`)
          setSelected(new Set(r.failed.map((f) => f.repo_id)))
          if (r.done && openId !== null && list.some((x) => x.repo_id === openId)) setOpenId(null)
        } catch (e) {
          notify(errText(e, '取消 Star 失败'), true)
        }
        load()
      },
    })

  const error = loadError || data?.error
  return (
    <Page>
      <PageHeader
        title="Star 仓库"
        description="给 Star 过的仓库打标签、写备注。标签和备注会多端同步，不会写回 GitHub。"
        meta={
          data && data.full_at > 0 ? (
            <span>
              {data.login && `@${data.login} · `}
              {rows.length} 个仓库 · 更新于 {ago(Math.max(data.checked_at, data.full_at))}
            </span>
          ) : undefined
        }
        actions={
          <>
            <button type="button" onClick={() => setDialog('lists')} className="ui-btn">
              <Download className="h-3.5 w-3.5" /> 导入 Lists
            </button>
            <button type="button" disabled={refreshing} onClick={refresh} className="ui-btn">
              <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} /> 刷新
            </button>
            <button type="button" onClick={() => setDialog('add')} className="ui-btn ui-btn-primary">
              <Plus className="h-3.5 w-3.5" /> 添加 Star
            </button>
          </>
        }
      />

      {error && (
        <Notice
          tone="warn"
          icon={AlertTriangle}
          action={
            <button type="button" onClick={() => openPanelSettings('git')} className="ui-btn ui-btn-sm">
              GitHub 凭据设置
            </button>
          }
        >
          {error}
        </Notice>
      )}

      <Toolbar>
        <SearchField value={q} onChange={setQ} placeholder="搜索名称、描述、topics、标签、备注" />
        <select aria-label="按标签筛选" value={tag} onChange={(e) => setTag(e.target.value)} className="ui-select w-[calc(50%-4px)] sm:w-40">
          <option value="">全部标签</option>
          {tags.map(([t, n]) => (
            <option key={t} value={t}>
              {t}（{n}）
            </option>
          ))}
        </select>
        <select aria-label="按语言筛选" value={lang} onChange={(e) => setLang(e.target.value)} className="ui-select w-[calc(50%-4px)] sm:w-40">
          <option value="">全部语言</option>
          {langs.map(([l, n]) => (
            <option key={l} value={l}>
              {l}（{n}）
            </option>
          ))}
        </select>
        <select aria-label="按状态筛选" value={status} onChange={(e) => setStatus(e.target.value as Status)} className="ui-select w-[calc(50%-4px)] sm:w-36">
          <option value="">全部状态</option>
          <option value="untagged">未打标签</option>
          <option value="archived">已归档</option>
          <option value="stale">一年未更新</option>
        </select>
        <select aria-label="排序" value={sort} onChange={(e) => setSort(e.target.value as Sort)} className="ui-select w-[calc(50%-4px)] sm:w-36">
          <option value="starred">最近 Star</option>
          <option value="pushed">最近推送</option>
          <option value="stars">Star 数</option>
          <option value="name">名称</option>
        </select>
      </Toolbar>

      {!data && !loadError ? (
        <div className="space-y-2">
          {Array.from({ length: 6 }, (_, i) => (
            <div key={i} className="ui-skeleton h-16 rounded-xl" />
          ))}
        </div>
      ) : visible.length === 0 ? (
        <EmptyState icon={StarIcon} title={rows.length ? '没有符合筛选条件的仓库' : '还没有 Star 仓库'} />
      ) : (
        <Card flush>
          <div className="flex min-h-12 flex-wrap items-center gap-2 border-b border-hairline-soft bg-surface px-4 py-2 text-[12px] text-muted">
            <label className="flex cursor-pointer items-center gap-2">
              <input
                type="checkbox"
                checked={picked.length === visible.length}
                ref={(el) => {
                  if (el) el.indeterminate = picked.length > 0 && picked.length < visible.length
                }}
                onChange={() => setSelected(picked.length === visible.length ? new Set() : new Set(visible.map((r) => r.repo_id)))}
              />
              {picked.length ? `已选 ${picked.length} 个` : `${visible.length} 个仓库`}
            </label>
            {picked.length > 0 && (
              <div className="ml-auto flex items-center gap-1.5">
                <button type="button" onClick={() => setDialog('tags')} className="ui-btn ui-btn-sm">
                  <Tags className="h-3.5 w-3.5" /> 标签
                </button>
                <button type="button" onClick={() => unstar(picked)} className="ui-btn ui-btn-sm hover:text-tone-error">
                  <StarOff className="h-3.5 w-3.5" /> 取消 Star
                </button>
              </div>
            )}
          </div>
          <div className="divide-y divide-hairline-soft">
            {visible.slice(0, limit).map((r) => (
              <div key={r.repo_id} className="ui-row-hover flex items-start gap-3 px-4 py-3">
                <input type="checkbox" aria-label={`选择 ${r.full_name}`} checked={selected.has(r.repo_id)} onChange={() => toggle(r.repo_id)} className="mt-1" />
                <button type="button" onClick={() => setOpenId(r.repo_id)} className="min-w-0 flex-1 space-y-1 text-left">
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                    <span className="break-all text-[14px] font-medium text-ink">{r.full_name}</span>
                    {r.archived && <Pill tone="warn">已归档</Pill>}
                    {r.private && <Tag>私有</Tag>}
                    {r.tags.map((t) => (
                      <Pill key={t} tone="info">
                        {t}
                      </Pill>
                    ))}
                  </div>
                  {r.description && <div className="line-clamp-2 text-[13px] text-body">{r.description}</div>}
                  {r.note && <div className="line-clamp-1 text-[12px] text-muted">备注：{r.note}</div>}
                  <div className="flex flex-wrap gap-x-3 text-[12px] tabular-nums text-muted">
                    {r.language && <span>{r.language}</span>}
                    <span>★ {compact(r.stars)}</span>
                    <span>推送于 {ago(r.pushed_at)}</span>
                    <span className="hidden sm:inline">Star 于 {ago(r.starred_at)}</span>
                  </div>
                </button>
                <a href={`https://github.com/${r.full_name}`} target="_blank" rel="noreferrer" aria-label="在 GitHub 打开" title="在 GitHub 打开" className="ui-icon-btn h-7 w-7 shrink-0">
                  <ExternalLink className="h-3.5 w-3.5" />
                </a>
              </div>
            ))}
          </div>
          {visible.length > limit && (
            <div className="border-t border-hairline-soft p-3 text-center">
              <button type="button" onClick={() => setLimit((n) => n + PAGE)} className="ui-btn ui-btn-sm">
                再显示 {Math.min(PAGE, visible.length - limit)} 个
              </button>
            </div>
          )}
        </Card>
      )}

      {open && <StarDrawer key={open.repo_id} row={open} allTags={allTags} onClose={() => setOpenId(null)} onChanged={load} onUnstar={() => unstar([open])} />}
      {dialog === 'add' && (
        <AddDialog
          onClose={() => setDialog('')}
          onAdded={(s) => {
            load()
            setOpenId(s.repo_id)
          }}
        />
      )}
      {dialog === 'tags' && <TagsDialog rows={picked} allTags={allTags} onClose={() => setDialog('')} onDone={load} />}
      {dialog === 'lists' && <ListsDialog onClose={() => setDialog('')} onDone={load} />}
    </Page>
  )
}

/** Tag chips with an input: Enter or a comma adds, suggestions come from the tags in use. */
function TagInput({ value, onChange, suggestions, placeholder = '输入标签后回车' }: { value: string[]; onChange: (v: string[]) => void; suggestions: string[]; placeholder?: string }) {
  const [text, setText] = useState('')
  const add = (raw: string) => {
    const next = [...value]
    for (const t of raw.split(/[,，]/).map((x) => x.trim().replace(/\s+/g, ' '))) {
      if (t && !next.some((x) => x.toLowerCase() === t.toLowerCase())) next.push(t)
    }
    setText('')
    if (next.length !== value.length) onChange(next)
  }
  const free = suggestions.filter((s) => !value.includes(s) && s.toLowerCase().includes(text.trim().toLowerCase())).slice(0, 12)
  return (
    <div className="space-y-2">
      {value.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {value.map((t) => (
            <Pill key={t} tone="info">
              {t}
              <button type="button" aria-label={`移除标签 ${t}`} onClick={() => onChange(value.filter((x) => x !== t))} className="-mr-1 rounded-full p-0.5 hover:bg-surface-strong">
                <X className="h-3 w-3" />
              </button>
            </Pill>
          ))}
        </div>
      )}
      <input
        value={text}
        aria-label={placeholder}
        onChange={(e) => (/[,，]$/.test(e.target.value) ? add(e.target.value) : setText(e.target.value))}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
            e.preventDefault()
            add(text)
          }
        }}
        onBlur={() => text.trim() && add(text)}
        placeholder={placeholder}
        className="ui-input"
      />
      {free.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {free.map((s) => (
            <button key={s} type="button" onMouseDown={(e) => e.preventDefault()} onClick={() => add(s)} className="rounded border border-hairline px-1.5 text-[12px] leading-5 text-muted hover:text-ink">
              + {s}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

function StarDrawer({ row, allTags, onClose, onChanged, onUnstar }: { row: Row; allTags: string[]; onClose: () => void; onChanged: () => void; onUnstar: () => void }) {
  const { notify } = useShell()
  const [note, setNote] = useState(row.note)
  const [savingNote, setSavingNote] = useState(false)
  const [readme, setReadme] = useState<{ path: string; content: string } | null>(null)
  const [readmeError, setReadmeError] = useState('')
  const [release, setRelease] = useState<Release | null | undefined>(undefined)
  const [releaseError, setReleaseError] = useState('')
  const [busy, setBusy] = useState('')

  useEffect(() => {
    let gone = false
    githubApi.readme(row.full_name).then(
      (r) => !gone && setReadme(r),
      (e) => !gone && setReadmeError(errText(e, 'README 加载失败')),
    )
    githubApi.release(row.full_name).then(
      (r) => !gone && setRelease(r),
      (e) => !gone && setReleaseError(errText(e, '版本加载失败')),
    )
    return () => {
      gone = true
    }
  }, [row.full_name])

  const save = async (patch: Partial<{ tags: string[]; note: string; watch: boolean }>) => {
    try {
      // The other fields go back as stored, so saving a tag does not save a half-typed note.
      await githubApi.saveMeta(row.repo_id, { tags: row.tags, note: row.note, watch: row.watch, ...patch })
      onChanged()
      return true
    } catch (e) {
      notify(errText(e, '保存失败'), true)
      return false
    }
  }

  const act = async (key: string, fn: () => Promise<void>, failed: string) => {
    setBusy(key)
    try {
      await fn()
    } catch (e) {
      notify(errText(e, failed), true)
    } finally {
      setBusy('')
    }
  }
  const url = `https://github.com/${row.full_name}`
  // 源码 / 项目 through their capabilities (the buttons hide when those modules are off).
  const codelabOn = useCapabilityAvailable('codelab.add_repo.v1')
  const projectsOn = useCapabilityAvailable('projects.import_remote.v1')
  const readmeOn = useCapabilityAvailable('projects.render_readme.v1')
  const [html, setHtml] = useState('')
  useEffect(() => {
    setHtml('')
    if (!readme || !/\.(md|markdown|mdown)$/i.test(readme.path)) return
    const raw = { exists: true as const, source: 'remote' as const, format: 'markdown' as const, path: readme.path, content: readme.content, raw_base_url: `https://raw.githubusercontent.com/${row.full_name}/${row.default_branch || 'HEAD'}` }
    // 项目 resolves the README's relative links and images; without it the Markdown renders as is.
    if (!readmeOn) {
      setHtml(renderMarkdown(readme.content || ''))
      return
    }
    type R = ProjectsFrontendCapabilities['projects.render_readme.v1']
    let alive = true
    getGitHubContext()
      ?.capabilities.call<R['req'], R['res']>('projects.render_readme.v1', { repo: { id: '', github_repo: row.full_name, repo_remote: url, default_branch: row.default_branch }, readme: raw })
      .then(
        (r) => alive && setHtml(r.html),
        () => alive && setHtml(renderMarkdown(readme.content || '')),
      )
    return () => {
      alive = false
    }
  }, [readme, readmeOn, row.full_name, row.default_branch, url])
  const releaseHtml = useMemo(() => (release?.body ? renderMarkdown(release.body) : ''), [release])

  return (
    <>
      <Drawer
        title={row.full_name}
        description={
          <>
            {row.language && <Tag>{row.language}</Tag>}
            <Tag>★ {compact(row.stars)}</Tag>
            {row.license && <Tag>{row.license}</Tag>}
            {row.archived && <Pill tone="warn">已归档</Pill>}
          </>
        }
        width="lg"
        onClose={onClose}
        headerExtra={
          <a href={url} target="_blank" rel="noreferrer" aria-label="在 GitHub 打开" title="在 GitHub 打开" className="ui-icon-btn h-8 w-8 sm:h-7 sm:w-7">
            <ExternalLink className="h-4 w-4" />
          </a>
        }
        footer={
          <>
            <div className="flex flex-wrap gap-2">
              {codelabOn && (
                <button
                  type="button"
                  disabled={!!busy}
                  onClick={() =>
                    act(
                      'codelab',
                      async () => {
                        type A = CodelabFrontendCapabilities['codelab.add_repo.v1']
                        const r = await getGitHubContext()!.capabilities.call<A['req'], A['res']>('codelab.add_repo.v1', { remote_url: `${url}.git`, auto_clone: true, note })
                        notify(r.existed ? '源码阅读中已有这个仓库' : '已加入源码阅读，正在克隆')
                      },
                      '加入源码阅读失败',
                    )
                  }
                  className="ui-btn"
                >
                  {busy === 'codelab' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <BookMarked className="h-3.5 w-3.5" />} {note.trim() ? '带备注加入源码阅读' : '加入源码阅读'}
                </button>
              )}
              {projectsOn && (
                <button
                  type="button"
                  disabled={!!busy}
                  onClick={() =>
                    act(
                      'clone',
                      async () => {
                        // Registers the repository as a project first; cloning then binds its folder.
                        type I = ProjectsFrontendCapabilities['projects.import_remote.v1']
                        const ctx = getGitHubContext()!
                        const r = await ctx.capabilities.call<I['req'], I['res']>('projects.import_remote.v1', {
                          mode: 'reference',
                          items: [{ name: row.full_name.split('/')[1], repo_url: `${url}.git`, github_repo: row.full_name, default_branch: row.default_branch, description: row.description }],
                        })
                        const res = r.results?.[0]
                        if (!res?.project) throw new Error(res?.error || r.errors?.[0]?.error || '登记项目失败')
                        const project = res.project as { name?: string; local_dir?: string } & NonNullable<typeof res.project>
                        if (project.local_dir) notify(`「${project.name}」已克隆到 ${project.local_dir}`)
                        else {
                          // 项目's own clone dialog (projects.open_clone_dialog.v1).
                          type O = ProjectsFrontendCapabilities['projects.open_clone_dialog.v1']
                          const done = await ctx.capabilities.call<O['req'], O['res']>('projects.open_clone_dialog.v1', { project }, { timeoutMs: 24 * 3600_000 })
                          if (done.cloned) notify(`已克隆「${project.name}」`)
                        }
                      },
                      '克隆失败',
                    )
                  }
                  className="ui-btn"
                >
                  {busy === 'clone' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FolderGit2 className="h-3.5 w-3.5" />} 克隆为项目
                </button>
              )}
            </div>
            <button type="button" onClick={onUnstar} className="ui-btn hover:text-tone-error">
              <StarOff className="h-3.5 w-3.5" /> 取消 Star
            </button>
          </>
        }
      >
        {row.description && <p className="text-[13px] leading-relaxed text-body">{row.description}</p>}
        {row.homepage && /^https?:\/\//i.test(row.homepage) && (
          <a href={row.homepage} target="_blank" rel="noreferrer" className="block break-all text-[13px] text-primary hover:underline">
            {row.homepage}
          </a>
        )}
        {!!row.topics?.length && (
          <div className="flex flex-wrap gap-1.5">
            {row.topics.map((t) => (
              <Tag key={t}>{t}</Tag>
            ))}
          </div>
        )}
        <div>
          <div className="ui-label">标签</div>
          <TagInput value={row.tags} suggestions={allTags} onChange={(tags) => void save({ tags })} />
        </div>
        <Field label="备注">
          <textarea rows={3} maxLength={2000} value={note} onChange={(e) => setNote(e.target.value)} className="ui-textarea" />
        </Field>
        {note !== row.note && (
          <button
            type="button"
            disabled={savingNote}
            onClick={async () => {
              setSavingNote(true)
              if (await save({ note })) notify('已保存备注')
              setSavingNote(false)
            }}
            className="ui-btn ui-btn-sm ui-btn-primary"
          >
            保存备注
          </button>
        )}
        <SettingRow title="关注新版本" description="即使关闭了「跟踪所有 Star 仓库」，也在动态中显示它的新版本。">
          <Switch label="关注新版本" checked={row.watch} onChange={(watch) => void save({ watch })} />
        </SettingRow>

        <section className="space-y-2 border-t border-hairline-soft pt-4">
          <h3 className="text-[13px] font-semibold text-ink">最新版本</h3>
          {releaseError ? (
            <div className="text-muted">{releaseError}</div>
          ) : release === undefined ? (
            <div className="ui-skeleton h-8" />
          ) : release === null ? (
            <div className="text-muted">没有发布过版本</div>
          ) : (
            <>
              <a href={release.html_url} target="_blank" rel="noreferrer" className="text-primary hover:underline">
                {release.name || release.tag_name}
              </a>
              <span className="ml-2 text-[12px] text-muted">
                {release.tag_name} · {ago(Date.parse(release.published_at) / 1000)}
              </span>
              {releaseHtml && (
                <details>
                  <summary className="cursor-pointer text-[12px] text-muted">更新说明</summary>
                  <div className="note-prose readme-prose mt-2" dangerouslySetInnerHTML={{ __html: releaseHtml }} />
                </details>
              )}
            </>
          )}
        </section>
        <section className="space-y-2 border-t border-hairline-soft pt-4">
          <h3 className="text-[13px] font-semibold text-ink">{readme?.path || 'README'}</h3>
          {readmeError ? (
            <div className="text-muted">{readmeError}</div>
          ) : !readme ? (
            <div className="ui-skeleton h-40" />
          ) : html ? (
            <ReadmeBody html={html} />
          ) : (
            <pre className="overflow-x-auto whitespace-pre-wrap break-words font-mono text-[12px] text-body">{readme.content || '没有 README'}</pre>
          )}
        </section>
      </Drawer>
    </>
  )
}

function ReadmeBody({ html }: { html: string }) {
  const markup = useMemo(() => ({ __html: html }), [html])
  return (
    <div
      className="note-prose readme-prose"
      onClick={(e) => {
        const a = (e.target as HTMLElement).closest('a')
        if (!a) return
        const href = a.getAttribute('href') || ''
        if (a.hasAttribute('data-readme-unresolved')) e.preventDefault()
        if (!href.startsWith('#')) return
        // In-page anchors must not change the panel's own hash.
        e.preventDefault()
        let slug = href.slice(1)
        try {
          slug = decodeURIComponent(slug)
        } catch {
          /* keep as is */
        }
        const target = [...e.currentTarget.querySelectorAll<HTMLElement>('[data-readme-slug]')].find((h) => h.dataset.readmeSlug === slug.toLowerCase())
        target?.scrollIntoView({ behavior: 'smooth', block: 'start' })
      }}
      dangerouslySetInnerHTML={markup}
    />
  )
}

function AddDialog({ onClose, onAdded }: { onClose: () => void; onAdded: (s: Star) => void }) {
  const { notify } = useShell()
  const [repo, setRepo] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const submit = async () => {
    if (!repo.trim() || busy) return
    setBusy(true)
    setError('')
    try {
      const s = await githubApi.star(repo.trim())
      notify(`已 Star「${s.full_name}」`)
      onClose()
      onAdded(s)
    } catch (e) {
      setError(errText(e, '添加失败'))
      setBusy(false)
    }
  }
  return (
    <Dialog
      title="添加 Star"
      description="会在你的 GitHub 账号上 Star 这个仓库。"
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button type="button" disabled={!repo.trim() || busy} onClick={submit} className="ui-btn ui-btn-primary">
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 添加
          </button>
        </>
      }
    >
      {error && <Notice tone="error">{error}</Notice>}
      <Field label="仓库地址">
        <input autoFocus value={repo} onChange={(e) => setRepo(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && void submit()} placeholder="owner/repo 或 https://github.com/owner/repo" className="ui-input font-mono" />
      </Field>
    </Dialog>
  )
}

function TagsDialog({ rows, allTags, onClose, onDone }: { rows: Row[]; allTags: string[]; onClose: () => void; onDone: () => void }) {
  const { notify } = useShell()
  const [add, setAdd] = useState<string[]>([])
  const [remove, setRemove] = useState<string[]>([])
  const [busy, setBusy] = useState(false)
  const present = tally(rows.flatMap((r) => r.tags))
  return (
    <Dialog
      title={`修改 ${rows.length} 个仓库的标签`}
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button
            type="button"
            disabled={busy || (!add.length && !remove.length)}
            onClick={async () => {
              setBusy(true)
              try {
                const r = await githubApi.tags(rows.map((x) => x.repo_id), add, remove)
                notify(`已更新 ${r.changed} 个仓库`)
                onDone()
                onClose()
              } catch (e) {
                notify(errText(e, '保存失败'), true)
                setBusy(false)
              }
            }}
            className="ui-btn ui-btn-primary"
          >
            保存
          </button>
        </>
      }
    >
      <div>
        <div className="ui-label">添加标签</div>
        <TagInput value={add} onChange={setAdd} suggestions={allTags} />
      </div>
      {present.length > 0 && (
        <div>
          <div className="ui-label">移除标签</div>
          <div className="flex flex-wrap gap-x-4 gap-y-2">
            {present.map(([t, n]) => (
              <label key={t} className="flex cursor-pointer items-center gap-1.5 text-[13px] text-body">
                <input type="checkbox" checked={remove.includes(t)} onChange={() => setRemove(remove.includes(t) ? remove.filter((x) => x !== t) : [...remove, t])} />
                {t}（{n}）
              </label>
            ))}
          </div>
        </div>
      )}
    </Dialog>
  )
}

function ListsDialog({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const { notify } = useShell()
  const [lists, setLists] = useState<StarList[] | null>(null)
  const [error, setError] = useState('')
  const [picked, setPicked] = useState<Set<string>>(new Set())
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    githubApi.lists().then(
      (r) => {
        setLists(r.items)
        setPicked(new Set(r.items.filter((l) => l.count).map((l) => l.id)))
      },
      (e) => setError(errText(e, '读取 Lists 失败')),
    )
  }, [])
  return (
    <Dialog
      title="导入 GitHub Lists"
      description="把列表名作为标签加到其中的仓库上。已有标签保留，GitHub 上的 Lists 不会改动。"
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button
            type="button"
            disabled={busy || !picked.size}
            onClick={async () => {
              setBusy(true)
              try {
                const r = await githubApi.importLists([...picked])
                notify(r.changed ? `已更新 ${r.changed} 个标签归属` : '标签已是最新，没有改动')
                onDone()
                onClose()
              } catch (e) {
                notify(errText(e, '导入失败'), true)
                setBusy(false)
              }
            }}
            className="ui-btn ui-btn-primary"
          >
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 导入 {picked.size} 个列表
          </button>
        </>
      }
    >
      {error ? (
        <Notice tone="error">{error}</Notice>
      ) : !lists ? (
        <div className="ui-skeleton h-24" />
      ) : lists.length === 0 ? (
        <div className="py-6 text-center text-[13px] text-muted">你的 GitHub 账号还没有创建 Lists</div>
      ) : (
        <div className="divide-y divide-hairline-soft">
          {lists.map((l) => (
            <label key={l.id} className="flex cursor-pointer items-start gap-3 py-2.5">
              <input
                type="checkbox"
                className="mt-1"
                disabled={!l.count}
                checked={picked.has(l.id)}
                onChange={() => {
                  const next = new Set(picked)
                  if (!next.delete(l.id)) next.add(l.id)
                  setPicked(next)
                }}
              />
              <span className="min-w-0">
                <span className="block text-[13px] font-medium text-ink">
                  {l.name}（{l.count}）
                </span>
                <span className="line-clamp-2 break-all text-[12px] text-muted">{l.count ? l.repos.map((r) => r.full_name).join('、') + (l.count > l.repos.length ? ' 等' : '') : '空列表'}</span>
              </span>
            </label>
          ))}
        </div>
      )}
    </Dialog>
  )
}
