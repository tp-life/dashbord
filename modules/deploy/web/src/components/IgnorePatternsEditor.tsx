import { useState } from 'react'
import { FolderX, Plus, X } from 'lucide-react'
import { FolderPickerModal } from './FolderPickerModal'

const COMMON_PRESETS = ['uploads', 'data', 'storage', 'logs', 'tmp', '*.log', '.env']

function normalizePattern(raw: string): string {
  let s = raw.trim().replace(/\\/g, '/')
  while (s.startsWith('./')) s = s.slice(2)
  s = s.replace(/^\/+/, '')
  return s
}

/** Converts an absolute picked folder into a relative path under localDir when possible. */
function toRelativeIgnorePath(picked: string, localDir: string): string {
  const cleanPicked = picked.trim().replace(/\\/g, '/').replace(/\/+$/, '')
  const cleanBase = localDir.trim().replace(/\\/g, '/').replace(/\/+$/, '')
  if (!cleanPicked) return ''
  if (cleanBase && cleanPicked.startsWith(cleanBase + '/')) {
    return cleanPicked.slice(cleanBase.length + 1)
  }
  if (cleanBase && cleanPicked === cleanBase) {
    return ''
  }
  const parts = cleanPicked.split('/').filter(Boolean)
  return parts[parts.length - 1] || cleanPicked
}

interface Props {
  value: string[]
  onChange: (next: string[]) => void
  localDir?: string
  disabled?: boolean
  compact?: boolean
  onPickerOpenChange?: (open: boolean) => void
  onNotify?: (msg: string, isError?: boolean) => void
}

export function IgnorePatternsEditor({
  value,
  onChange,
  localDir = '',
  disabled = false,
  compact = false,
  onPickerOpenChange,
  onNotify,
}: Props) {
  const [draft, setDraft] = useState('')
  const [pickerOpen, setPickerOpen] = useState(false)

  const setPicker = (open: boolean) => {
    setPickerOpen(open)
    onPickerOpenChange?.(open)
  }

  const addPatterns = (items: string[]) => {
    const existing = new Set(value)
    const next = [...value]
    let added = 0
    for (const raw of items) {
      const p = normalizePattern(raw)
      if (!p || existing.has(p)) continue
      existing.add(p)
      next.push(p)
      added++
    }
    if (added > 0) onChange(next)
  }

  const commitDraft = () => {
    if (!draft.trim()) return
    addPatterns(draft.split(/[,，\n]+/))
    setDraft('')
  }

  const removePattern = (pat: string) => {
    onChange(value.filter((x) => x !== pat))
  }

  const handlePickedFolder = (chosen: string) => {
    const cleanBase = localDir.trim().replace(/\\/g, '/').replace(/\/+$/, '')
    const cleanChosen = chosen.trim().replace(/\\/g, '/').replace(/\/+$/, '')
    if (cleanBase && cleanChosen === cleanBase) {
      onNotify?.('不能忽略项目根目录本身，请选择里面的子文件夹', true)
      return
    }
    const rel = toRelativeIgnorePath(chosen, localDir)
    if (!rel) return
    if (cleanBase && !cleanChosen.startsWith(cleanBase + '/')) {
      onNotify?.(`所选目录不在项目目录下，已按目录名「${rel}」添加忽略规则`)
    }
    addPatterns([rel])
  }

  const unusedPresets = COMMON_PRESETS.filter((p) => !value.includes(p))

  return (
    <div className={`space-y-2 rounded-lg border border-hairline-soft bg-surface ${compact ? 'p-3' : 'p-3.5'}`}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <div className="font-medium text-ink">忽略不上传的文件夹 / 文件规则</div>
          <div className="text-[12px] text-muted">
            发版打包时自动跳过这些本地目录或文件（如本地运行日志、缓存、数据库），支持目录路径（如 <code className="text-body">logs</code>、<code className="text-body">data/runs</code>）与通配符（如 <code className="text-body">*.log</code>）
          </div>
        </div>
        <button
          type="button"
          disabled={disabled}
          onClick={() => setPicker(true)}
          className="ui-btn h-7 shrink-0 px-2.5 text-[12px]"
          title="从项目目录中选择不想上传的文件夹"
        >
          <FolderX className="h-3.5 w-3.5 text-tone-warn" /> 选择忽略目录
        </button>
      </div>

      {value.length > 0 ? (
        <div className="flex flex-wrap gap-1.5">
          {value.map((pat) => (
            <span
              key={pat}
              className="inline-flex items-center gap-1 rounded-md border border-hairline bg-canvas px-2 py-0.5 font-mono text-[12px] text-body"
            >
              <span>{pat}</span>
              {!disabled && (
                <button
                  type="button"
                  onClick={() => removePattern(pat)}
                  className="rounded p-0.5 text-muted hover:bg-surface-strong hover:text-tone-error"
                  aria-label={`移除忽略规则 ${pat}`}
                >
                  <X className="h-3 w-3" />
                </button>
              )}
            </span>
          ))}
        </div>
      ) : (
        <div className="text-[12px] text-muted-soft">当前未配置忽略规则，将上传映射目录内的全部文件</div>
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
          placeholder="输入文件夹名或规则回车添加，如 logs, data/runtime, *.log"
          className="ui-input min-w-[200px] flex-1 font-mono"
        />
        <button
          type="button"
          disabled={disabled || !draft.trim()}
          onClick={commitDraft}
          className="ui-btn h-9 shrink-0 px-3 text-xs disabled:opacity-40"
        >
          <Plus className="h-3.5 w-3.5" /> 添加
        </button>
      </div>

      {unusedPresets.length > 0 && !disabled && (
        <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-muted">
          <span>常用排除：</span>
          {unusedPresets.map((preset) => (
            <button
              key={preset}
              type="button"
              onClick={() => addPatterns([preset])}
              className="rounded border border-dashed border-hairline bg-canvas px-1.5 py-0.5 font-mono text-muted transition hover:border-hairline-strong hover:text-ink"
            >
              + {preset}
            </button>
          ))}
        </div>
      )}

      <FolderPickerModal
        open={pickerOpen}
        initialPath={localDir || ''}
        title="选择发版时不上传的文件夹"
        onClose={() => setPicker(false)}
        onSelect={handlePickedFolder}
      />
    </div>
  )
}
