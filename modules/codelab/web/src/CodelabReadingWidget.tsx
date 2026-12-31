import { useCallback, useEffect, useRef, useState } from 'react'
import { FolderGit2 } from 'lucide-react'
import { authLostEvent } from '@workbench/shell'
import { useLiveEvent } from './runtime'
import { MeterBar } from './runtime'
import { Widget } from './runtime'
import { codelabApi, type CodelabRepo } from './api'

let codelabCache: { repos: CodelabRepo[]; at: number } | null = null
let codelabAuthBound = false
function ensureCodelabAuthReset() {
  if (codelabAuthBound || typeof window === 'undefined') return
  codelabAuthBound = true
  window.addEventListener(authLostEvent(), () => {
    codelabCache = null
  })
}

export function CodelabReadingWidget({ active = true }: { active?: boolean }) {
  ensureCodelabAuthReset()
  const [repos, setRepos] = useState<CodelabRepo[] | null>(() => codelabCache?.repos ?? null)
  const abortRef = useRef<AbortController | null>(null)
  const load = useCallback((force = false) => {
    if (!active) return
    if (!force && codelabCache && Date.now() - codelabCache.at < 15_000) return
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    codelabApi
      .listRepos(ctl.signal)
      .then((r) => {
        if (ctl.signal.aborted) return
        const next = r.items || []
        codelabCache = { repos: next, at: Date.now() }
        setRepos(next)
      })
      .catch(() => {
        if (!ctl.signal.aborted) setRepos((p) => p ?? [])
      })
  }, [active])
  useEffect(() => {
    if (!active) {
      abortRef.current?.abort()
      return
    }
    load(false)
    return () => abortRef.current?.abort()
  }, [active, load])
  useLiveEvent((ev) => {
    if (ev.type === 'codelab.changed' || ev.type === 'reset') {
      codelabCache = null
      load(true)
    }
  })

  return (
    <Widget
      title="源码阅读"
      icon={FolderGit2}
      iconTone="text-tone-info bg-tone-info-soft border-tone-info-line"
      href="#practice/repos"
      linkLabel="打开源码"
      meta={repos && <span className="font-mono text-[11px] font-normal tabular-nums text-muted">{repos.length} 个仓库</span>}
    >
      <div className="flex-1 p-4">
        {repos === null ? (
          <div className="space-y-2">
            <div className="ui-skeleton h-10" />
            <div className="ui-skeleton h-10" />
          </div>
        ) : repos.length === 0 ? (
          <div className="py-5 text-center text-[12px] text-muted">暂无阅读仓库，去推荐清单挑一个开始吧</div>
        ) : (
          <div className="space-y-2.5">
            {repos.slice(0, 3).map((r) => {
              const pct = r.steps_total ? Math.round(((r.steps_done || 0) / r.steps_total) * 100) : 0
              return (
                <a
                  key={r.id}
                  href={`#practice/repo:${r.id}`}
                  className="block rounded-lg border border-hairline-soft bg-surface px-3 py-2.5 transition-colors hover:border-hairline-strong"
                >
                  <div className="flex items-center justify-between gap-2 text-[13px]">
                    <span className="truncate font-medium text-ink">{r.display_name}</span>
                    <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted">
                      {r.steps_total ? `${r.steps_done || 0}/${r.steps_total} 步` : `${r.files_read || 0} 文件`}
                    </span>
                  </div>
                  {r.steps_total ? (
                    <div className="mt-2">
                      <MeterBar value={pct} progress />
                    </div>
                  ) : null}
                </a>
              )
            })}
          </div>
        )}
      </div>
    </Widget>
  )
}
