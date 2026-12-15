import { useEffect, useState } from 'react'
import { AlertTriangle, Download, Loader2 } from 'lucide-react'
import { useShell } from '../../shell/context'
import { Notice, Page, PageHeader, Tag } from '../../ui/kit'
import { codelabApi, type CodelabRepo, type RecommendedRepo } from './api'

export function RecommendedView({ onAdded }: { onAdded: (repo: CodelabRepo, startFile: string) => void }) {
  const { notify } = useShell()
  const [items, setItems] = useState<RecommendedRepo[] | null>(null)
  const [busy, setBusy] = useState('')
  const [err, setErr] = useState('')

  useEffect(() => {
    codelabApi
      .recommended()
      .then((r) => setItems(r.items || []))
      .catch(() => setItems([]))
  }, [])

  const add = async (it: RecommendedRepo) => {
    setBusy(it.repo)
    setErr('')
    try {
      const r = await codelabApi.addRepo({
        remote_url: it.remote_url,
        display_name: it.name,
        ref: it.ref,
        subdir: it.subdir,
        auto_clone: true,
      })
      if (!r.repo.cloned) notify(`正在后台克隆「${it.name}」，完成后即可阅读`)
      onAdded(r.repo, it.start_file)
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : '操作失败')
    } finally {
      setBusy('')
    }
  }

  return (
    <Page>
      <PageHeader title="推荐源码清单" description="精选高价值 Go 开源项目，标注推荐版本、关注焦点与切入文件，一键克隆开始导读。" />

      {err && (
        <Notice tone="warn" icon={AlertTriangle}>
          {err}
        </Notice>
      )}

      {items === null ? (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
          {Array.from({ length: 4 }, (_, i) => (
            <div key={i} className="ui-skeleton h-40 rounded-xl" />
          ))}
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
          {items.map((it) => (
            <div key={it.repo} className="ui-card flex flex-col justify-between gap-4 p-5">
              <div className="space-y-2">
                <div className="flex items-center justify-between gap-2">
                  <h3 className="text-[15px] font-semibold text-ink">{it.name}</h3>
                  <span className="text-[12px] tracking-tight text-tone-warn" aria-label={`难度 ${it.difficulty} 星`}>
                    {'★'.repeat(it.difficulty)}
                  </span>
                </div>
                <div className="text-[13px] font-medium text-primary-ink">{it.focus}</div>
                <p className="text-[13px] leading-relaxed text-muted">{it.reason}</p>
              </div>
              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-hairline-soft pt-3 text-[12px] text-muted">
                <div className="flex flex-wrap items-center gap-1.5">
                  <Tag mono>{it.ref}</Tag>
                  <Tag mono>{it.start_file}</Tag>
                </div>
                <button type="button" disabled={busy === it.repo} onClick={() => add(it)} className="ui-btn ui-btn-sm">
                  {busy === it.repo ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />}
                  {busy === it.repo ? '添加中…' : '克隆并阅读'}
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
    </Page>
  )
}
