import { useState } from 'react'
import { FolderLock, Plus, X } from 'lucide-react'

const COMMON_SHARED_PRESETS = ['uploads', 'public/uploads', 'data', 'storage', 'logs']

export function normalizeSharedDirs(rawList: string[]): string[] {
  const cleaned: string[] = []
  const seen = new Set<string>()
  for (const item of rawList) {
    let s = item.trim().replace(/\\/g, '/')
    while (s.startsWith('./')) s = s.slice(2)
    s = s.replace(/^\/+|\/+$/g, '')
    if (!s) continue
    const segs = s.split('/').filter(Boolean)
    if (segs.length === 0 || segs.some((seg) => seg === '.' || seg === '..')) continue
    const norm = segs.join('/')
    if (norm === '.env' || norm === '.manifest.json' || seen.has(norm)) continue
    seen.add(norm)
    cleaned.push(norm)
  }
  return cleaned.filter((cand) => !cleaned.some((other) => other !== cand && cand.startsWith(other + '/')))
}

interface Props {
  value: string[]
  onChange: (next: string[]) => void
  disabled?: boolean
  compact?: boolean
}

export function SharedDirsEditor({ value, onChange, disabled = false, compact = false }: Props) {
  const [draft, setDraft] = useState('')
  const normalized = normalizeSharedDirs(value || [])

  const addDirs = (items: string[]) => {
    const next = normalizeSharedDirs([...normalized, ...items])
    if (next.length !== normalized.length || next.some((v, i) => v !== normalized[i])) {
      onChange(next)
    }
  }

  const commitDraft = () => {
    if (!draft.trim()) return
    addDirs(draft.split(/[,，\n]+/))
    setDraft('')
  }

  const removeDir = (dir: string) => {
    onChange(normalized.filter((x) => x !== dir))
  }

  const unusedPresets = COMMON_SHARED_PRESETS.filter(
    (p) => !normalized.includes(p) && !normalized.some((other) => p.startsWith(other + '/')),
  )

  return (
    <div className={`space-y-2 rounded-lg border border-hairline-soft bg-surface ${compact ? 'p-3' : 'p-3.5'}`}>
      <div className="space-y-0.5">
        <div className="flex items-center gap-1.5 font-medium text-ink">
          <FolderLock className="h-3.5 w-3.5 text-tone-ok" />
          <span>运行期持久化保留目录（软链至 shared/&lt;目录&gt;，重发版与回滚永不覆盖、不删除）</span>
        </div>
        <div className="text-[12px] text-muted">
          用于挂载运行过程中产生数据的目录（如用户上传图片 <code className="text-body">uploads</code>、数据库 <code className="text-body">data</code>、附件 <code className="text-body">storage</code> 等），存量文件会自动无损迁移至 <code className="text-body">shared/</code>；即使未在此处添加，发版时也会自动比对构建清单保留运行期新增或修改的文件。
        </div>
      </div>

      {normalized.length > 0 ? (
        <div className="flex flex-wrap gap-1.5">
          {normalized.map((dir) => (
            <span
              key={dir}
              className="inline-flex items-center gap-1.5 rounded-md border border-hairline bg-tone-ok-soft px-2 py-0.5 font-mono text-[12px] text-tone-ok"
            >
              <span>{dir}</span>
              <span className="text-[11px] opacity-75">→ shared/{dir}</span>
              {!disabled && (
                <button
                  type="button"
                  onClick={() => removeDir(dir)}
                  className="rounded p-0.5 text-tone-ok hover:bg-surface-strong hover:text-tone-error"
                  aria-label={`移除持久化目录 ${dir}`}
                >
                  <X className="h-3 w-3" />
                </button>
              )}
            </span>
          ))}
        </div>
      ) : (
        <div className="text-[12px] text-muted-soft">
          当前未配置专属共享目录软链（默认仍会自动保留版本目录内运行期新增或修改的文件；若频繁上传图片/附件，建议添加 <code className="font-mono">uploads</code> 等目录）
        </div>
      )}

      <div className="flex flex-wrap items-center gap-2">
        <input
          value={draft}
          disabled={disabled}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault()
              commitDraft()
            }
          }}
          placeholder="输入工作目录下的相对路径回车添加，如 uploads, public/uploads, data"
          className="ui-input min-w-[200px] flex-1 font-mono"
        />
        <button
          type="button"
          disabled={disabled || !draft.trim()}
          onClick={commitDraft}
          className="ui-btn h-9 shrink-0 px-3 text-xs disabled:opacity-40"
        >
          <Plus className="h-3.5 w-3.5" /> 添加目录
        </button>
      </div>

      {unusedPresets.length > 0 && !disabled && (
        <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-muted">
          <span>一键添加常用目录：</span>
          {unusedPresets.map((preset) => (
            <button
              key={preset}
              type="button"
              onClick={() => addDirs([preset])}
              className="rounded border border-dashed border-hairline bg-canvas px-1.5 py-0.5 font-mono text-muted transition hover:border-hairline-strong hover:text-ink"
            >
              + {preset}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}
