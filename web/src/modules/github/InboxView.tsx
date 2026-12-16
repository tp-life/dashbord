import { useCallback, useEffect, useMemo, useState } from 'react'
import { AlertTriangle, Check, CheckCheck, ExternalLink, GitPullRequest, Loader2, RefreshCw, Sparkles } from 'lucide-react'
import { useSettingsChanged, useShell } from '../../shell/context'
import { Switch } from '../../ui/forms'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, Segmented, StatusDot, Tag, Toolbar } from '../../ui/kit'
import { ago, errText, githubApi, type InboxItem, type InboxSnapshot } from './api'

const GROUP_LABEL: Record<InboxItem['group'], string> = { notification: '通知', review: '待 Review', my_pr: '我的 PR', issue: 'Issue', release: '新版本' }
type Filter = 'all' | InboxItem['group']

export function InboxView({ rev }: { rev: number }) {
  const { notify, openPanelSettings } = useShell()
  const [snap, setSnap] = useState<InboxSnapshot | null>(null)
  const [loadError, setLoadError] = useState('')
  const [group, setGroup] = useState<Filter>('all')
  const [unreadOnly, setUnreadOnly] = useState(false)
  const [busy, setBusy] = useState('')
  const [summaries, setSummaries] = useState<Record<string, string>>({})

  const load = useCallback(() => {
    githubApi.inbox().then(
      (s) => {
        setSnap(s)
        setLoadError('')
      },
      (e) => setLoadError(errText(e, '加载失败')),
    )
  }, [])
  useEffect(load, [load, rev])

  const run = async (key: string, fn: () => Promise<unknown>, failed: string) => {
    setBusy(key)
    try {
      await fn()
    } catch (e) {
      notify(errText(e, failed), true)
    } finally {
      setBusy('')
    }
  }
  const refresh = () => run('refresh', async () => setSnap(await githubApi.refresh()), '刷新失败')
  // New credentials: what is shown belongs to the previous account.
  useSettingsChanged('git', () => void refresh())

  const all = useMemo(() => snap?.items || [], [snap])
  const items = useMemo(() => all.filter((it) => (group === 'all' || it.group === group) && (!unreadOnly || it.unread)), [all, group, unreadOnly])
  const count = (g: InboxItem['group']) => all.filter((it) => it.group === g).length
  const sections = [
    { title: '需要我处理', items: items.filter((it) => it.action) },
    { title: '更新', items: items.filter((it) => !it.action) },
  ].filter((s) => s.items.length > 0)
  const failed = Object.entries(snap?.failed || {})

  return (
    <Page>
      <PageHeader
        title="GitHub 动态"
        description="通知、待 Review、我的 PR、关注仓库的 Issue，以及近 30 天的新版本。"
        meta={snap && snap.fetched_at > 0 ? <span>更新于 {ago(snap.fetched_at)}</span> : undefined}
        actions={
          <>
            <button
              type="button"
              disabled={!!busy || !all.some((it) => it.unread)}
              onClick={() =>
                run(
                  'read-all',
                  async () => {
                    await githubApi.readAll()
                    load()
                  },
                  '全部已读失败',
                )
              }
              className="ui-btn"
            >
              <CheckCheck className="h-3.5 w-3.5" /> 全部已读
            </button>
            <button type="button" disabled={busy === 'refresh'} onClick={refresh} className="ui-btn">
              <RefreshCw className={`h-3.5 w-3.5 ${busy === 'refresh' ? 'animate-spin' : ''}`} /> 刷新
            </button>
          </>
        }
      />

      <Toolbar
        end={
          <label className="flex cursor-pointer items-center gap-2 text-[13px] text-body">
            <Switch label="只看未读" checked={unreadOnly} onChange={setUnreadOnly} />
            <span>只看未读</span>
          </label>
        }
      >
        <div className="max-w-full overflow-x-auto">
          <Segmented<Filter>
            value={group}
            onChange={setGroup}
            options={[
              { value: 'all', label: '全部' },
              { value: 'notification', label: '通知', count: snap?.unread_notifs || 0 },
              { value: 'review', label: '待 Review', count: count('review') },
              { value: 'my_pr', label: '我的 PR', count: count('my_pr') },
              { value: 'issue', label: 'Issue', count: count('issue') },
              { value: 'release', label: '新版本', count: snap?.new_releases || 0 },
            ]}
          />
        </div>
      </Toolbar>

      {(loadError || snap?.error) && (
        <Notice
          tone="warn"
          icon={AlertTriangle}
          action={
            <button type="button" onClick={() => openPanelSettings('git')} className="ui-btn ui-btn-sm">
              GitHub 凭据设置
            </button>
          }
        >
          {loadError || snap?.error}
        </Notice>
      )}
      {failed.length > 0 && (
        <Notice tone="warn" icon={AlertTriangle}>
          部分内容没有更新，仍显示上次的结果：
          {failed.map(([g, why]) => `${GROUP_LABEL[g as InboxItem['group']] || g}（${why}）`).join('；')}
        </Notice>
      )}

      {!snap && !loadError ? (
        <div className="space-y-2">
          {Array.from({ length: 5 }, (_, i) => (
            <div key={i} className="ui-skeleton h-16 rounded-xl" />
          ))}
        </div>
      ) : items.length === 0 ? (
        <EmptyState icon={GitPullRequest} title={all.length ? '没有符合筛选条件的动态' : '暂无 GitHub 动态'} />
      ) : (
        sections.map((s) => (
          <Card key={s.title} flush title={`${s.title}（${s.items.length}）`}>
            <div className="divide-y divide-hairline-soft">
              {s.items.map((it) => (
                <div key={it.id} className="space-y-2.5 px-4 py-3.5 sm:px-5">
                  <div className="flex flex-wrap items-start justify-between gap-x-3 gap-y-2 sm:flex-nowrap">
                    <div className="min-w-0 flex-1 space-y-1">
                      <div className="flex flex-wrap items-center gap-2">
                        {it.unread && <StatusDot tone="info" />}
                        <Tag>{GROUP_LABEL[it.group]}</Tag>
                        <span className="min-w-0 break-all font-mono text-[12px] text-muted">{it.repo}</span>
                        {it.draft && <Tag>草稿</Tag>}
                        {it.ci_state === 'failure' && <Pill tone="error">CI 失败</Pill>}
                        {it.ci_state === 'pending' && <Pill tone="info">CI 运行中</Pill>}
                        {it.ci_state === 'success' && <Pill tone="ok">CI 通过</Pill>}
                        {it.review === 'approved' && <Pill tone="ok">已批准</Pill>}
                        {it.review === 'changes_requested' && <Pill tone="warn">要求修改</Pill>}
                      </div>
                      <a href={it.url} target="_blank" rel="noreferrer" className="block break-words text-[14px] font-medium text-ink hover:text-primary">
                        {it.title}
                      </a>
                      <div className="text-[12px] text-muted">
                        {it.subtitle && <>{it.subtitle} · </>}
                        {ago(Date.parse(it.updated_at) / 1000)}
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      {it.group === 'notification' && it.unread && (
                        <button
                          type="button"
                          disabled={busy === it.id}
                          onClick={() =>
                            run(
                              it.id,
                              async () => {
                                await githubApi.markRead(it.id)
                                load()
                              },
                              '标为已读失败',
                            )
                          }
                          className="ui-btn ui-btn-sm"
                        >
                          <Check className="h-3.5 w-3.5" /> 标为已读
                        </button>
                      )}
                      {it.group === 'release' && it.body && (
                        <button
                          type="button"
                          disabled={busy === it.id}
                          onClick={() =>
                            run(
                              it.id,
                              async () => {
                                const r = await githubApi.releaseSummary(it.repo, it.tag_name || '', it.body || '')
                                setSummaries((prev) => ({ ...prev, [it.id]: r.summary }))
                              },
                              'AI 总结失败',
                            )
                          }
                          className="ui-btn ui-btn-sm"
                        >
                          {busy === it.id ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />} AI 总结
                        </button>
                      )}
                      <a href={it.url} target="_blank" rel="noreferrer" aria-label="在 GitHub 打开" title="在 GitHub 打开" className="ui-icon-btn h-7 w-7">
                        <ExternalLink className="h-3.5 w-3.5" />
                      </a>
                    </div>
                  </div>
                  {summaries[it.id] && (
                    <div className="whitespace-pre-wrap rounded-lg border border-hairline-soft bg-surface p-3 text-[13px] leading-relaxed text-body">{summaries[it.id]}</div>
                  )}
                </div>
              ))}
            </div>
          </Card>
        ))
      )}
    </Page>
  )
}
