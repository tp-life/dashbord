import { useCallback, useEffect, useRef, useState } from 'react'
import { Bell } from 'lucide-react'
import { authLostEvent } from '@workbench/shell'
import { useLiveEvent } from './runtime'
import { StatusDot, Tag } from './runtime'
import { Widget } from './runtime'
import { errText, githubApi, type InboxSnapshot } from './api'

let githubInboxCache: { snap: InboxSnapshot; at: number } | null = null
let githubAuthBound = false
function ensureGithubAuthReset() {
  if (githubAuthBound || typeof window === 'undefined') return
  githubAuthBound = true
  window.addEventListener(authLostEvent(), () => {
    githubInboxCache = null
  })
}

/** 首页 › GitHub 动态: what waits for the user first, then the newest updates. */
export function GitHubInboxWidget({ active = true }: { active?: boolean }) {
  ensureGithubAuthReset()
  const [snap, setSnap] = useState<InboxSnapshot | null>(() => githubInboxCache?.snap ?? null)
  const [error, setError] = useState('')
  const abortRef = useRef<AbortController | null>(null)
  const liveTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const load = useCallback((force = false) => {
    if (!active) return
    if (!force && githubInboxCache && Date.now() - githubInboxCache.at < 15_000) return
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    githubApi.inbox(ctl.signal).then(
      (s) => {
        if (ctl.signal.aborted) return
        githubInboxCache = { snap: s, at: Date.now() }
        setSnap(s)
        setError('')
      },
      (e) => {
        if (!ctl.signal.aborted) setError(errText(e, '加载失败'))
      },
    )
  }, [active])
  useEffect(() => {
    if (!active) {
      abortRef.current?.abort()
      return
    }
    load(false)
    return () => abortRef.current?.abort()
  }, [active, load])
  useEffect(() => () => {
    if (liveTimer.current) clearTimeout(liveTimer.current)
  }, [])
  useLiveEvent((ev) => {
    if (ev.type === 'github.changed' || ev.type === 'reset') {
      githubInboxCache = null
      if (!active) return
      if (liveTimer.current) clearTimeout(liveTimer.current)
      liveTimer.current = setTimeout(() => load(true), 500)
    }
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
