import { useCallback, useEffect, useState } from 'react'
import { Bell } from 'lucide-react'
import { useLiveEvent } from '../../shell/live'
import { StatusDot, Tag } from '../../ui/kit'
import { Widget } from '../../workbench/HomeWidgets'
import { errText, githubApi, type InboxSnapshot } from './api'

/** 首页 › GitHub 动态: what waits for the user first, then the newest updates. */
export function GitHubInboxWidget({ active = true }: { active?: boolean }) {
  const [snap, setSnap] = useState<InboxSnapshot | null>(null)
  const [error, setError] = useState('')
  const load = useCallback(() => {
    if (!active) return
    githubApi.inbox().then(
      (s) => {
        setSnap(s)
        setError('')
      },
      (e) => setError(errText(e, '加载失败')),
    )
  }, [active])
  useEffect(load, [load])
  useLiveEvent((ev) => {
    if (ev.type === 'github.changed' || ev.type === 'reset') load()
  })
  const items = snap?.items || []
  const shown = [...items.filter((it) => it.action), ...items.filter((it) => !it.action)].slice(0, 5)

  return (
    <Widget
      title="GitHub 动态"
      icon={Bell}
      iconTone="text-body bg-surface border-hairline"
      href="#github/inbox"
      linkLabel="全部动态"
      meta={
        snap && (
          <span className="font-mono text-[11px] font-normal tabular-nums text-muted">
            {snap.unread_notifs} 未读 · {snap.review_count} Review
          </span>
        )
      }
    >
      <div className="flex-1 p-4">
        {!snap && !error ? (
          <div className="space-y-2">
            <div className="ui-skeleton h-8" />
            <div className="ui-skeleton h-8" />
          </div>
        ) : shown.length === 0 ? (
          <div className="py-5 text-center text-[12px] text-muted">{error || snap?.error || '暂无 GitHub 动态'}</div>
        ) : (
          <div className="divide-y divide-hairline-soft">
            {shown.map((it) => (
              <a
                key={it.id}
                href={it.url}
                target="_blank"
                rel="noreferrer"
                className="ui-row-hover flex items-center justify-between gap-2 rounded-md px-1.5 py-2 text-[13px]"
              >
                <span className="flex min-w-0 items-center gap-2">
                  {it.action ? <StatusDot tone="warn" /> : it.unread ? <StatusDot tone="info" /> : null}
                  <span className="truncate text-ink">{it.title}</span>
                </span>
                <Tag mono>{it.repo.split('/').pop()}</Tag>
              </a>
            ))}
          </div>
        )}
      </div>
    </Widget>
  )
}
