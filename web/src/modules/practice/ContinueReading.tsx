import { useEffect, useState } from 'react'
import { Code2 } from 'lucide-react'
import { Card, Tag } from '../../ui/kit'
import { codelabApi, type CodelabRepo } from '../codelab/api'

/** The next step of the repositories read most recently (源码 routes), opened right at its file. */
export function ContinueReading({ rev, onOpen }: { rev: number; onOpen: (id: string, at?: { file: string; line?: number }) => void }) {
  const [repos, setRepos] = useState<CodelabRepo[]>([])
  useEffect(() => {
    codelabApi
      .listRepos()
      .then((r) =>
        setRepos(
          (r.items || [])
            .filter((x) => x.cloned && x.next_step)
            .sort((a, b) => (b.last_active_at || 0) - (a.last_active_at || 0))
            .slice(0, 2),
        ),
      )
      .catch(() => {})
  }, [rev])
  if (repos.length === 0) return null

  return (
    <Card title="继续阅读" description="最近在读的源码，从下一步接着看" flush>
      <div className="divide-y divide-hairline-soft">
        {repos.map((r) => {
          const st = r.next_step!
          return (
            <div key={r.id} className="ui-row-hover flex items-center justify-between gap-4 px-5 py-3.5">
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <Tag>
                    第 {st.index + 1}/{st.total} 步
                  </Tag>
                  <span className="truncate text-[14px] font-medium text-ink">{r.display_name}</span>
                  <span className="truncate text-[12px] text-muted">{st.goal}</span>
                </div>
                <div className="mt-1.5 text-[13px] leading-relaxed text-body">{st.question}</div>
                <div className="mt-1 truncate font-mono text-[12px] text-muted">
                  {st.file}
                  {st.symbol ? ` · ${st.symbol}` : ''}
                  {st.est_min ? ` · 约 ${st.est_min} 分钟` : ''}
                </div>
              </div>
              <button type="button" onClick={() => onOpen(r.id, { file: st.file, line: st.line || undefined })} className="ui-btn shrink-0">
                <Code2 className="h-3.5 w-3.5" /> 继续
              </button>
            </div>
          )
        })}
      </div>
    </Card>
  )
}
