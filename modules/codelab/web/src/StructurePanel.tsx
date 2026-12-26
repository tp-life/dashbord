import { FileCode2, FolderTree, Settings2 } from 'lucide-react'
import { Tag } from './runtime'
import type { RepoProfile } from './api'

/** Language-agnostic structure tab for non-Go repositories (replaces empty Go-only tabs). */
export function StructurePanel({
  profile,
  onOpen,
}: {
  profile: RepoProfile | null
  onOpen: (path: string, line?: number) => void
}) {
  if (!profile) {
    return <div className="px-3 py-10 text-center text-[12px] text-muted">正在扫描仓库结构…</div>
  }

  return (
    <div className="space-y-3 p-1 text-[12px]">
      {profile.entry_candidates.length > 0 && (
        <div className="space-y-1">
          <div className="flex items-center gap-1 px-1 text-[11px] font-semibold text-muted">
            <FileCode2 className="h-3 w-3" /> 入口候选
          </div>
          {profile.entry_candidates.map((ep) => (
            <button
              key={`${ep.path}:${ep.line}`}
              type="button"
              onClick={() => onOpen(ep.path, ep.line || 1)}
              className="block w-full rounded-lg border border-hairline-soft bg-canvas px-2.5 py-2 text-left transition hover:border-accent/50"
            >
              <div className="truncate font-mono text-[11px] font-medium text-accent">{ep.path}</div>
              <div className="truncate text-[11px] text-muted">{ep.reason}</div>
            </button>
          ))}
        </div>
      )}

      {profile.manifests.length > 0 && (
        <div className="space-y-1">
          <div className="flex items-center gap-1 px-1 text-[11px] font-semibold text-muted">
            <Settings2 className="h-3 w-3" /> 清单与配置
          </div>
          {profile.manifests.map((mf) => (
            <button
              key={mf.path}
              type="button"
              onClick={() => onOpen(mf.path, 1)}
              className="block w-full truncate rounded-md px-2 py-1 text-left font-mono text-[11px] text-ink hover:bg-surface-strong/70"
            >
              {mf.path}
            </button>
          ))}
        </div>
      )}

      {profile.top_dirs.length > 0 && (
        <div className="space-y-1">
          <div className="flex items-center gap-1 px-1 text-[11px] font-semibold text-muted">
            <FolderTree className="h-3 w-3" /> 核心目录
          </div>
          {profile.top_dirs.map((d) => (
            <div key={d.path} className="space-y-1 rounded-lg border border-hairline-soft bg-canvas p-2">
              <div className="flex items-center justify-between gap-1">
                <span className="truncate font-mono text-[11px] font-medium text-ink">{d.path}</span>
                <Tag>{d.files}</Tag>
              </div>
              {d.sample_files && d.sample_files.length > 0 && (
                <div className="flex flex-wrap gap-1">
                  {d.sample_files.slice(0, 3).map((sf) => (
                    <button
                      key={sf}
                      type="button"
                      onClick={() => onOpen(sf, 1)}
                      className="max-w-full truncate rounded bg-surface px-1.5 py-0.5 font-mono text-[10px] text-muted hover:text-accent"
                    >
                      {sf.split('/').pop()}
                    </button>
                  ))}
                </div>
              )}
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
