import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  FileCode2,
  FolderLock,
  FolderOpen,
  History,
  Loader2,
  Plus,
  RefreshCw,
  RotateCcw,
  Save,
  ShieldCheck,
  Sparkles,
  Upload,
  X,
} from 'lucide-react'
import { api, formatBytes } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import type { SharedDiffResult, SharedPathMode, SharedPathRule, SharedPathStatusItem } from '../../../types'
import { useFocusTrap } from '../../../ui/modal'
import { FolderPickerModal } from './FolderPickerModal'

const COMMON_RULE_PRESETS: SharedPathRule[] = [
  { path: 'uploads', mode: 'seed_once' },
  { path: 'public/uploads', mode: 'seed_once' },
  { path: 'data', mode: 'seed_once' },
  { path: 'storage', mode: 'seed_once' },
  { path: 'config.yaml', mode: 'protected_config' },
  { path: 'config.json', mode: 'protected_config' },
  { path: 'conf/config.yaml', mode: 'protected_config' },
]

export function guessSharedPathMode(rawPath: string): SharedPathMode {
  const lower = rawPath.trim().toLowerCase()
  const base = lower.split('/').pop() || lower
  const dot = base.lastIndexOf('.')
  const ext = dot >= 0 ? base.slice(dot) : ''
  if (['.yaml', '.yml', '.toml', '.ini', '.conf', '.cfg', '.properties', '.cnf', '.jsonc'].includes(ext)) {
    return 'protected_config'
  }
  if (ext === '.json' && (lower.includes('config') || lower.includes('setting') || lower.startsWith('conf/'))) {
    return 'protected_config'
  }
  return 'seed_once'
}

export function cleanSharedRelPath(raw: string): string {
  let s = raw.trim().replace(/\\/g, '/')
  while (s.startsWith('./')) s = s.slice(2)
  s = s.replace(/^\/+|\/+$/g, '')
  if (!s) return ''
  const segs = s.split('/').filter(Boolean)
  if (segs.length === 0 || segs.some((seg) => seg === '.' || seg === '..')) return ''
  const norm = segs.join('/')
  if (norm === '.env' || norm === '.manifest.json') return ''
  return norm
}

export function normalizeSharedDirs(rawList: string[]): string[] {
  const cleaned: string[] = []
  const seen = new Set<string>()
  for (const item of rawList || []) {
    const norm = cleanSharedRelPath(item)
    if (!norm || seen.has(norm)) continue
    seen.add(norm)
    cleaned.push(norm)
  }
  return cleaned.filter((cand) => !cleaned.some((other) => other !== cand && cand.startsWith(other + '/')))
}

export function normalizeSharedPaths(rules: SharedPathRule[], legacyDirs?: string[]): SharedPathRule[] {
  const combined: SharedPathRule[] = [...(rules || [])]
  for (const d of legacyDirs || []) {
    combined.push({ path: d, mode: 'seed_once' })
  }
  const byPath = new Map<string, SharedPathMode>()
  const order: string[] = []
  for (const r of combined) {
    const p = cleanSharedRelPath(r.path)
    if (!p) continue
    let mode: SharedPathMode = r.mode === 'protected_config' || r.mode === 'seed_once' ? r.mode : guessSharedPathMode(p)
    if (!byPath.has(p)) {
      order.push(p)
      byPath.set(p, mode)
    } else if (mode === 'protected_config') {
      byPath.set(p, mode)
    }
  }
  return order
    .filter((cand) => !order.some((other) => other !== cand && cand.startsWith(other + '/')))
    .map((p) => ({ path: p, mode: byPath.get(p) || 'seed_once' }))
}

function toRelativeProjectPath(picked: string, localDir: string): string {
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

/* =========================== Diff & Online Remote Config Modal =========================== */

interface DiffLine {
  type: 'same' | 'add' | 'del'
  text: string
  localNo?: number
  remoteNo?: number
}

function buildSimpleLineDiff(remoteText: string, localText: string): DiffLine[] {
  const rLines = remoteText.replace(/\r\n/g, '\n').split('\n')
  const lLines = localText.replace(/\r\n/g, '\n').split('\n')
  if (rLines.length * lLines.length > 250_000) {
    const out: DiffLine[] = []
    const max = Math.max(rLines.length, lLines.length)
    for (let i = 0; i < max; i++) {
      const r = rLines[i]
      const l = lLines[i]
      if (r === l) {
        out.push({ type: 'same', text: r ?? '', remoteNo: i + 1, localNo: i + 1 })
      } else {
        if (r !== undefined) out.push({ type: 'del', text: r, remoteNo: i + 1 })
        if (l !== undefined) out.push({ type: 'add', text: l, localNo: i + 1 })
      }
    }
    return out
  }

  const m = rLines.length
  const n = lLines.length
  const dp: Uint16Array[] = Array.from({ length: m + 1 }, () => new Uint16Array(n + 1))
  for (let i = m - 1; i >= 0; i--) {
    for (let j = n - 1; j >= 0; j--) {
      dp[i][j] = rLines[i] === lLines[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1])
    }
  }
  const res: DiffLine[] = []
  let i = 0
  let j = 0
  while (i < m && j < n) {
    if (rLines[i] === lLines[j]) {
      res.push({ type: 'same', text: rLines[i], remoteNo: i + 1, localNo: j + 1 })
      i++
      j++
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      res.push({ type: 'del', text: rLines[i], remoteNo: i + 1 })
      i++
    } else {
      res.push({ type: 'add', text: lLines[j], localNo: j + 1 })
      j++
    }
  }
  while (i < m) {
    res.push({ type: 'del', text: rLines[i], remoteNo: i + 1 })
    i++
  }
  while (j < n) {
    res.push({ type: 'add', text: lLines[j], localNo: j + 1 })
    j++
  }
  return res
}

export function SharedDiffModal({
  open,
  deploymentId,
  relPath,
  onClose,
  onSaved,
  onNotify,
}: {
  open: boolean
  deploymentId: string
  relPath: string
  onClose: () => void
  onSaved?: () => void
  onNotify?: (msg: string, isError?: boolean) => void
}) {
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [restoring, setRestoring] = useState(false)
  const [data, setData] = useState<SharedDiffResult | null>(null)
  const [error, setError] = useState('')
  const [viewMode, setViewMode] = useState<'diff' | 'edit'>('diff')
  const [draft, setDraft] = useState('')
  const [backupBeforeSave, setBackupBeforeSave] = useState(true)
  const layerRef = useRef<HTMLDivElement | null>(null)

  useEscape(open, onClose)
  useFocusTrap(layerRef, open)

  const loadDiff = useCallback(async () => {
    if (!deploymentId || !relPath) return
    setLoading(true)
    setError('')
    try {
      const res = await api<SharedDiffResult>(
        `/api/deployments/${deploymentId}/shared-diff?path=${encodeURIComponent(relPath)}`,
      )
      setData(res)
      setDraft(res.remote_exists ? res.remote_content : res.local_content)
      if (!res.local_exists && res.remote_exists) {
        setViewMode('edit')
      } else {
        setViewMode('diff')
      }
    } catch (e: any) {
      setError(e.message || '读取配置对比失败')
    } finally {
      setLoading(false)
    }
  }, [deploymentId, relPath])

  useEffect(() => {
    if (open) loadDiff()
  }, [open, loadDiff])

  const diffLines = useMemo(() => {
    if (!data || data.is_binary) return []
    return buildSimpleLineDiff(data.remote_content || '', data.local_content || '')
  }, [data])

  const saveRemote = async () => {
    if (!data) return
    setSaving(true)
    try {
      await api(`/api/deployments/${deploymentId}/shared-file`, {
        method: 'PUT',
        body: JSON.stringify({
          path: relPath,
          content: draft,
          backup: backupBeforeSave,
        }),
      })
      onNotify?.(backupBeforeSave ? `已保存远端 shared/${relPath}（原文件已留存 .bak 备份）` : `已保存远端 shared/${relPath}`)
      await loadDiff()
      onSaved?.()
    } catch (e: any) {
      onNotify?.(e.message || '保存远端配置失败', true)
    } finally {
      setSaving(false)
    }
  }

  const restoreBackup = async () => {
    setRestoring(true)
    try {
      const res = await api<{ message: string }>(`/api/deployments/${deploymentId}/shared-action`, {
        method: 'POST',
        body: JSON.stringify({ path: relPath, action: 'restore_backup' }),
      })
      onNotify?.(res.message || '已恢复 .bak 备份')
      await loadDiff()
      onSaved?.()
    } catch (e: any) {
      onNotify?.(e.message || '恢复备份失败', true)
    } finally {
      setRestoring(false)
    }
  }

  if (!open) return null

  const identical =
    Boolean(data?.local_exists && data?.remote_exists) &&
    (data?.local_sha256 ? data.local_sha256 === data.remote_sha256 : data?.local_content === data?.remote_content)

  return createPortal(
    <div
      ref={layerRef}
      className="ui-overlay fixed inset-0 z-[70] flex items-center justify-center p-4"
      onMouseDown={(e) => e.target === e.currentTarget && onClose()}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={`配置文件对比与在线编辑 ${relPath}`}
        className="flex h-[84vh] w-full max-w-5xl flex-col overflow-hidden rounded-xl border border-hairline bg-canvas shadow-2xl"
      >
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-surface px-5 py-3">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <FileCode2 className="h-4 w-4 shrink-0 text-tone-info" />
              <span className="truncate font-mono text-[13.5px] font-semibold text-ink">shared/{relPath}</span>
              {data && (
                <span
                  className={`rounded px-2 py-0.5 text-[11px] font-medium ${
                    !data.remote_exists
                      ? 'bg-tone-info-soft text-tone-info'
                      : identical
                      ? 'bg-tone-ok-soft text-tone-ok'
                      : 'bg-tone-warn-soft text-tone-warn'
                  }`}
                >
                  {!data.remote_exists ? '远端尚未初始化' : identical ? '本地与远端一致' : '本地与远端存在差异'}
                </span>
              )}
              {data?.has_backup && (
                <span className="rounded bg-surface-strong px-1.5 py-0.5 font-mono text-[11px] text-muted">含 .bak 备份</span>
              )}
            </div>
            {data?.remote_path && <div className="mt-0.5 font-mono text-[11.5px] text-muted">目标路径：{data.remote_path}</div>}
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <div className="inline-flex rounded-lg border border-hairline bg-canvas p-0.5 text-xs">
              <button
                type="button"
                onClick={() => setViewMode('diff')}
                className={`rounded-md px-2.5 py-1 font-medium transition ${
                  viewMode === 'diff' ? 'bg-tone-info-soft text-tone-info' : 'text-muted hover:text-ink'
                }`}
              >
                差异对比 (远端 vs 本地)
              </button>
              <button
                type="button"
                onClick={() => setViewMode('edit')}
                className={`rounded-md px-2.5 py-1 font-medium transition ${
                  viewMode === 'edit' ? 'bg-tone-info-soft text-tone-info' : 'text-muted hover:text-ink'
                }`}
              >
                在线编辑远端文件
              </button>
            </div>

            {data?.has_backup && (
              <button
                type="button"
                disabled={restoring || saving}
                onClick={restoreBackup}
                className="ui-btn h-8 px-2.5 text-xs !text-tone-warn"
                title="将 shared/<path>.bak 恢复为当前生效文件"
              >
                {restoring ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <History className="h-3.5 w-3.5" />}
                回退 .bak
              </button>
            )}

            <button type="button" onClick={onClose} className="ui-icon-btn h-8 w-8" aria-label="关闭">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        {loading ? (
          <div className="flex flex-1 items-center justify-center text-xs text-muted">
            <Loader2 className="mr-2 h-4 w-4 animate-spin" /> 正在读取本地与远端文件内容...
          </div>
        ) : error ? (
          <div className="m-5 rounded-lg border border-hairline bg-tone-error-soft p-4 text-xs text-tone-error">{error}</div>
        ) : data?.is_binary ? (
          <div className="flex flex-1 items-center justify-center p-8 text-center text-xs text-muted">
            检测到二进制文件（本地 SHA-256: <code className="font-mono">{data.local_sha256?.slice(0, 12) || '—'}</code> / 远端 SHA-256:{' '}
            <code className="font-mono">{data.remote_sha256?.slice(0, 12) || '—'}</code>），不支持文本对比或在线编辑。
          </div>
        ) : viewMode === 'diff' ? (
          <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-surface px-5 py-2 text-[12px] text-muted">
              <div className="flex items-center gap-4">
                <span className="inline-flex items-center gap-1 text-tone-error">
                  <span className="font-mono font-bold">-</span> 红色行：远端当前内容（若覆盖将被替换并备份至 .bak）
                </span>
                <span className="inline-flex items-center gap-1 text-tone-ok">
                  <span className="font-mono font-bold">+</span> 绿色行：本地项目最新内容
                </span>
              </div>
              {data?.local_exists && (
                <button
                  type="button"
                  onClick={() => {
                    setDraft(data.local_content)
                    setViewMode('edit')
                  }}
                  className="ui-btn h-7 px-2.5 text-[12px]"
                >
                  载入本地版本到编辑器微调
                </button>
              )}
            </div>
            <div className="min-h-0 flex-1 overflow-auto bg-canvas p-3 font-mono text-[12px] leading-relaxed">
              {!data?.remote_exists && data?.local_exists && (
                <div className="mb-2 rounded-md bg-tone-info-soft px-3 py-2 text-xs text-tone-info">
                  远端尚未生成该文件，首次部署时将自动把以下本地文件内容上传至 shared/{relPath} 并建立软链。
                </div>
              )}
              {diffLines.map((line, idx) => (
                <div
                  key={idx}
                  className={`flex whitespace-pre-wrap break-all px-2 py-0.5 ${
                    line.type === 'add'
                      ? 'bg-tone-ok-soft text-tone-ok'
                      : line.type === 'del'
                      ? 'bg-tone-error-soft text-tone-error'
                      : 'text-body'
                  }`}
                >
                  <span className="w-10 shrink-0 select-none text-right pr-2 text-[11px] opacity-60">{line.remoteNo ?? ''}</span>
                  <span className="w-10 shrink-0 select-none text-right pr-2 text-[11px] opacity-60">{line.localNo ?? ''}</span>
                  <span className="w-4 shrink-0 select-none font-bold">
                    {line.type === 'add' ? '+' : line.type === 'del' ? '-' : ' '}
                  </span>
                  <span className="flex-1">{line.text || ' '}</span>
                </div>
              ))}
            </div>
          </div>
        ) : (
          <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-surface px-5 py-2 text-xs">
              <div className="flex items-center gap-3 text-muted">
                <span>直接修改远端 <code className="font-mono text-ink">shared/{relPath}</code>（软链实时作用于当前版本，部分服务需重启读取新配置）</span>
                {data?.local_exists && (
                  <button
                    type="button"
                    onClick={() => setDraft(data.local_content)}
                    className="text-tone-info hover:underline"
                  >
                    填入本地文件内容
                  </button>
                )}
              </div>
              <div className="flex items-center gap-3">
                <label className="flex cursor-pointer items-center gap-1.5 text-[12px] text-body">
                  <input
                    type="checkbox"
                    checked={backupBeforeSave}
                    onChange={(e) => setBackupBeforeSave(e.target.checked)}
                  />
                  保存前备份 .bak
                </label>
                <button
                  type="button"
                  disabled={saving}
                  onClick={saveRemote}
                  className="ui-btn ui-btn-primary h-8"
                >
                  {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
                  保存到远端
                </button>
              </div>
            </div>
            <textarea
              spellCheck={false}
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              className="min-h-0 flex-1 resize-none bg-canvas p-4 font-mono text-[12.5px] leading-relaxed text-ink outline-none"
            />
          </div>
        )}
      </div>
    </div>,
    document.body,
  )
}

/* =========================== SharedPathsEditor =========================== */

interface SharedPathsProps {
  value: SharedPathRule[]
  onChange: (next: SharedPathRule[]) => void
  inherited?: SharedPathRule[]
  localDir?: string
  deploymentId?: string
  disabled?: boolean
  compact?: boolean
  title?: string
  onPickerOpenChange?: (open: boolean) => void
  onNotify?: (msg: string, isError?: boolean) => void
  onStatusChange?: (items: SharedPathStatusItem[]) => void
}

export function SharedPathsEditor({
  value,
  onChange,
  inherited = [],
  localDir = '',
  deploymentId,
  disabled = false,
  compact = false,
  title,
  onPickerOpenChange,
  onNotify,
  onStatusChange,
}: SharedPathsProps) {
  const [draft, setDraft] = useState('')
  const [draftMode, setDraftMode] = useState<'auto' | SharedPathMode>('auto')
  const [pickerOpen, setPickerOpen] = useState(false)
  const [statusMap, setStatusMap] = useState<Record<string, SharedPathStatusItem>>({})
  const [suggestions, setSuggestions] = useState<SharedPathRule[]>([])
  const [loadingStatus, setLoadingStatus] = useState(false)
  const [busyActionKey, setBusyActionKey] = useState('')
  const [confirmReinitPath, setConfirmReinitPath] = useState<string | null>(null)
  const [diffPath, setDiffPath] = useState<string | null>(null)

  const normalized = useMemo(() => normalizeSharedPaths(value || []), [value])
  const normInherited = useMemo(() => normalizeSharedPaths(inherited || []), [inherited])

  const setPicker = (open: boolean) => {
    setPickerOpen(open)
    onPickerOpenChange?.(open)
  }

  const setDiffModalPath = (p: string | null) => {
    setDiffPath(p)
    onPickerOpenChange?.(Boolean(p))
  }

  const refreshStatus = useCallback(async () => {
    if (!deploymentId) return
    setLoadingStatus(true)
    try {
      const res = await api<{ items: SharedPathStatusItem[]; suggestions: SharedPathRule[] }>(
        `/api/deployments/${deploymentId}/shared-status`,
      )
      const map: Record<string, SharedPathStatusItem> = {}
      for (const it of res.items || []) {
        map[it.path] = it
      }
      setStatusMap(map)
      setSuggestions(res.suggestions || [])
      onStatusChange?.(res.items || [])
    } catch {
      // ignore offline probe error inside form
    } finally {
      setLoadingStatus(false)
    }
  }, [deploymentId, onStatusChange])

  useEffect(() => {
    if (deploymentId) {
      refreshStatus()
    }
  }, [deploymentId, normalized.length, normInherited.length, refreshStatus])

  const addRules = (items: SharedPathRule[]) => {
    const next = normalizeSharedPaths([...normalized, ...items])
    if (
      next.length !== normalized.length ||
      next.some((r, i) => r.path !== normalized[i]?.path || r.mode !== normalized[i]?.mode)
    ) {
      onChange(next)
    }
  }

  const commitDraft = () => {
    if (!draft.trim()) return
    const parts = draft
      .split(/[,，\n]+/)
      .map((s) => cleanSharedRelPath(s))
      .filter(Boolean)
    if (parts.length === 0) return
    addRules(
      parts.map((p) => ({
        path: p,
        mode: draftMode === 'auto' ? guessSharedPathMode(p) : draftMode,
      })),
    )
    setDraft('')
  }

  const toggleRuleMode = (pathKey: string) => {
    const existing = normalized.find((r) => r.path === pathKey)
    if (existing) {
      const nextMode: SharedPathMode = existing.mode === 'protected_config' ? 'seed_once' : 'protected_config'
      onChange(normalized.map((r) => (r.path === pathKey ? { ...r, mode: nextMode } : r)))
      return
    }
    // Override an inherited rule at the deployment level
    const inh = normInherited.find((r) => r.path === pathKey)
    if (inh) {
      const nextMode: SharedPathMode = inh.mode === 'protected_config' ? 'seed_once' : 'protected_config'
      addRules([{ path: pathKey, mode: nextMode }])
    }
  }

  const removeRule = (pathKey: string) => {
    onChange(normalized.filter((r) => r.path !== pathKey))
  }

  const handlePickedPath = (chosen: string) => {
    const cleanBase = localDir.trim().replace(/\\/g, '/').replace(/\/+$/, '')
    const cleanChosen = chosen.trim().replace(/\\/g, '/').replace(/\/+$/, '')
    if (cleanBase && cleanChosen === cleanBase) {
      onNotify?.('不能直接添加整个项目根目录，请选择里面的子目录或配置文件', true)
      return
    }
    const rel = cleanSharedRelPath(toRelativeProjectPath(chosen, localDir))
    if (!rel) return
    const mode = draftMode === 'auto' ? guessSharedPathMode(rel) : draftMode
    addRules([{ path: rel, mode }])
  }

  const runSharedAction = async (relPath: string, action: 'fill_missing' | 'reinit' | 'push_config' | 'restore_backup') => {
    if (!deploymentId) return
    const key = `${relPath}:${action}`
    setBusyActionKey(key)
    try {
      const res = await api<{ message: string }>(`/api/deployments/${deploymentId}/shared-action`, {
        method: 'POST',
        body: JSON.stringify({
          path: relPath,
          action,
          confirm: action === 'reinit',
        }),
      })
      onNotify?.(res.message)
      setConfirmReinitPath(null)
      await refreshStatus()
    } catch (e: any) {
      onNotify?.(e.message || '执行操作失败', true)
    } finally {
      setBusyActionKey('')
    }
  }

  const allEffectivePaths = useMemo(() => {
    return normalizeSharedPaths([...normInherited, ...normalized])
  }, [normInherited, normalized])

  const ownSet = useMemo(() => new Set(normalized.map((r) => r.path)), [normalized])
  const inhSet = useMemo(() => new Set(normInherited.map((r) => r.path)), [normInherited])

  const quickPresets = useMemo(() => {
    const source = suggestions.length > 0 ? suggestions : COMMON_RULE_PRESETS
    return source.filter(
      (p) =>
        !allEffectivePaths.some(
          (e) => e.path === p.path || p.path.startsWith(e.path + '/') || e.path.startsWith(p.path + '/'),
        ),
    )
  }, [suggestions, allEffectivePaths])

  return (
    <div className={`space-y-2.5 rounded-lg border border-hairline-soft bg-surface ${compact ? 'p-3' : 'p-3.5'}`}>
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="space-y-0.5">
          <div className="flex items-center gap-1.5 font-medium text-ink">
            <FolderLock className="h-3.5 w-3.5 text-tone-ok" />
            <span>{title || '初始化文件与受保护配置管理（软链至 shared/<路径>）'}</span>
          </div>
          <div className="text-[12px] text-muted">
            <span className="text-tone-ok">仅首次初始化</span>：首次部署从本地上传至 <code className="text-body">shared/</code>，后续发版打包阶段自动跳过且永不覆盖远端（适合 <code className="text-body">uploads</code>、<code className="text-body">data</code>、初始库文件）；
            <span className="ml-1 text-tone-info">受保护配置</span>：首次自动上传本地配置文件，后续发版默认保留远端配置，若本地有改动会在发版台提示对比并可按需勾选覆盖（自动留 <code className="text-body">.bak</code>）。
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          {deploymentId && (
            <button
              type="button"
              disabled={loadingStatus}
              onClick={refreshStatus}
              className="ui-icon-btn h-7 w-7"
              title="刷新远端初始化与配置差异状态"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loadingStatus ? 'animate-spin' : ''}`} />
            </button>
          )}
          <button
            type="button"
            disabled={disabled}
            onClick={() => setPicker(true)}
            className="ui-btn h-7 shrink-0 px-2.5 text-[12px]"
            title="从本地项目目录中选择目录或配置文件"
          >
            <FolderOpen className="h-3.5 w-3.5 text-tone-info" /> 从本地目录选择
          </button>
        </div>
      </div>

      {allEffectivePaths.length > 0 ? (
        <div className="space-y-1.5">
          {allEffectivePaths.map((rule) => {
            const isOwn = ownSet.has(rule.path)
            const isInherited = inhSet.has(rule.path) && !isOwn
            const st = statusMap[rule.path]
            const isConfig = rule.mode === 'protected_config'

            return (
              <div
                key={rule.path}
                className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-hairline bg-canvas px-2.5 py-1.5 text-xs"
              >
                <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                  <button
                    type="button"
                    disabled={disabled}
                    onClick={() => toggleRuleMode(rule.path)}
                    title="点击切换策略：仅首次初始化 / 受保护配置"
                    className={`inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium transition ${
                      isConfig
                        ? 'bg-tone-info-soft text-tone-info hover:opacity-85'
                        : 'bg-tone-ok-soft text-tone-ok hover:opacity-85'
                    }`}
                  >
                    {isConfig ? <ShieldCheck className="h-3 w-3" /> : <FolderLock className="h-3 w-3" />}
                    {isConfig ? '受保护配置' : '仅首次初始化'}
                  </button>

                  <span className="font-mono font-medium text-ink">{rule.path}</span>
                  <span className="font-mono text-[11px] text-muted">→ shared/{rule.path}</span>

                  {isInherited && (
                    <span className="rounded bg-surface-strong px-1.5 py-0.5 text-[11px] text-muted">项目默认继承</span>
                  )}

                  {st && (
                    <>
                      {st.status === 'uninitialized' && (
                        <span className="rounded bg-tone-info-soft px-1.5 py-0.5 text-[11px] text-tone-info">
                          待首次部署自动上传
                        </span>
                      )}
                      {st.status === 'initialized_dir' && (
                        <span className="rounded bg-tone-ok-soft px-1.5 py-0.5 text-[11px] text-tone-ok">
                          远端已初始化（打包自动跳过）
                        </span>
                      )}
                      {st.status === 'synced' && (
                        <span className="rounded bg-tone-ok-soft px-1.5 py-0.5 text-[11px] text-tone-ok">
                          本地与远端一致 ({formatBytes(st.remote_size)})
                        </span>
                      )}
                      {st.status === 'modified' && (
                        <span className="rounded bg-tone-warn-soft px-1.5 py-0.5 text-[11px] font-medium text-tone-warn">
                          本地与远端有差异（默认保护远端）
                        </span>
                      )}
                      {st.status === 'remote_only' && (
                        <span className="rounded bg-surface-strong px-1.5 py-0.5 text-[11px] text-muted">
                          仅远端存在（受保护保留）
                        </span>
                      )}
                      {st.has_backup && (
                        <span className="rounded bg-surface-strong px-1.5 py-0.5 font-mono text-[10.5px] text-muted">
                          .bak
                        </span>
                      )}
                    </>
                  )}
                </div>

                <div className="flex flex-wrap items-center gap-1">
                  {deploymentId && st && (
                    <>
                      {!st.is_dir && !st.local_is_dir && (
                        <button
                          type="button"
                          onClick={() => setDiffModalPath(rule.path)}
                          className="rounded border border-hairline bg-surface px-2 py-0.5 text-[11px] text-body hover:border-hairline-strong hover:text-tone-info"
                        >
                          对比 / 在线改远端
                        </button>
                      )}
                      {isConfig && st.local_exists && !st.local_is_dir && st.status === 'modified' && (
                        <button
                          type="button"
                          disabled={Boolean(busyActionKey)}
                          onClick={() => runSharedAction(rule.path, 'push_config')}
                          className="rounded border border-hairline bg-tone-info-soft px-2 py-0.5 text-[11px] text-tone-info hover:opacity-85 disabled:opacity-40"
                          title="立即将本地文件覆盖至远端 shared/ 并留存 .bak"
                        >
                          {busyActionKey === `${rule.path}:push_config` ? '同步中...' : '推送本地覆盖'}
                        </button>
                      )}
                      {!isConfig && st.local_exists && (
                        <button
                          type="button"
                          disabled={Boolean(busyActionKey)}
                          onClick={() => runSharedAction(rule.path, 'fill_missing')}
                          className="rounded border border-hairline bg-surface px-2 py-0.5 text-[11px] text-body hover:border-hairline-strong hover:text-tone-ok disabled:opacity-40"
                          title="仅将本地新增的初始化模板文件补齐到远端 shared/，不覆盖任何已有文件"
                        >
                          {busyActionKey === `${rule.path}:fill_missing` ? (
                            '补齐中...'
                          ) : (
                            <span className="inline-flex items-center gap-0.5">
                              <Upload className="h-2.5 w-2.5" /> 补充缺失
                            </span>
                          )}
                        </button>
                      )}
                      {!isConfig && st.local_exists && st.initialized && (
                        confirmReinitPath === rule.path ? (
                          <span className="inline-flex items-center gap-1 rounded bg-tone-error-soft px-1.5 py-0.5 text-[11px] text-tone-error">
                            <span>备份 .bak 并重置？</span>
                            <button
                              type="button"
                              disabled={Boolean(busyActionKey)}
                              onClick={() => runSharedAction(rule.path, 'reinit')}
                              className="font-semibold underline"
                            >
                              确认
                            </button>
                            <button type="button" onClick={() => setConfirmReinitPath(null)} className="text-muted">
                              取消
                            </button>
                          </span>
                        ) : (
                          <button
                            type="button"
                            disabled={Boolean(busyActionKey)}
                            onClick={() => setConfirmReinitPath(rule.path)}
                            className="rounded border border-hairline bg-surface px-2 py-0.5 text-[11px] text-muted hover:border-hairline-strong hover:text-tone-warn disabled:opacity-40"
                            title="将远端当前目录/文件备份为 .bak 后，按本地重新初始化"
                          >
                            <RotateCcw className="mr-0.5 inline h-2.5 w-2.5" /> 重新初始化
                          </button>
                        )
                      )}
                      {st.has_backup && (
                        <button
                          type="button"
                          disabled={Boolean(busyActionKey)}
                          onClick={() => runSharedAction(rule.path, 'restore_backup')}
                          className="rounded border border-hairline bg-surface px-2 py-0.5 text-[11px] text-tone-warn hover:border-hairline-strong disabled:opacity-40"
                          title="从 shared/<路径>.bak 备份恢复"
                        >
                          恢复 .bak
                        </button>
                      )}
                    </>
                  )}

                  {isOwn && !disabled && (
                    <button
                      type="button"
                      onClick={() => removeRule(rule.path)}
                      className="rounded p-1 text-muted hover:bg-surface-strong hover:text-tone-error"
                      aria-label={`移除规则 ${rule.path}`}
                    >
                      <X className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
              </div>
            )
          })}
        </div>
      ) : (
        <div className="text-[12px] text-muted-soft">
          当前未配置专属初始化/受保护路径（运行期产生的文件仍会自动按构建清单保留；若有 <code className="font-mono">uploads</code> 或 <code className="font-mono">config.yaml</code> 建议添加至上方托管）
        </div>
      )}

      <div className="flex flex-wrap items-center gap-2">
        <select
          disabled={disabled}
          value={draftMode}
          onChange={(e) => setDraftMode(e.target.value as any)}
          className="ui-select h-9 w-40 text-xs"
        >
          <option value="auto">自动识别类型</option>
          <option value="seed_once">仅首次初始化</option>
          <option value="protected_config">受保护配置文件</option>
        </select>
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
          placeholder="输入相对路径回车添加，如 uploads, data/init.db, config.yaml"
          className="ui-input min-w-[200px] flex-1 font-mono"
        />
        <button
          type="button"
          disabled={disabled || !draft.trim()}
          onClick={commitDraft}
          className="ui-btn h-9 shrink-0 px-3 text-xs disabled:opacity-40"
        >
          <Plus className="h-3.5 w-3.5" /> 添加规则
        </button>
      </div>

      {quickPresets.length > 0 && !disabled && (
        <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-muted">
          <span className="inline-flex items-center gap-1">
            {suggestions.length > 0 && <Sparkles className="h-3 w-3 text-tone-info" />}
            {suggestions.length > 0 ? '检测到本地项目可托管项：' : '快捷添加常用项：'}
          </span>
          {quickPresets.map((preset) => (
            <button
              key={preset.path}
              type="button"
              onClick={() => addRules([preset])}
              className="inline-flex items-center gap-1 rounded border border-dashed border-hairline bg-canvas px-1.5 py-0.5 font-mono text-muted transition hover:border-hairline-strong hover:text-ink"
            >
              <span>+ {preset.path}</span>
              <span className={`text-[10px] ${preset.mode === 'protected_config' ? 'text-tone-info' : 'text-tone-ok'}`}>
                ({preset.mode === 'protected_config' ? '配置保护' : '首次初始化'})
              </span>
            </button>
          ))}
        </div>
      )}

      <FolderPickerModal
        open={pickerOpen}
        initialPath={localDir || ''}
        allowFile
        title="选择仅首次初始化的目录/文件，或受保护的配置文件"
        onClose={() => setPicker(false)}
        onSelect={handlePickedPath}
      />

      {deploymentId && diffPath && (
        <SharedDiffModal
          open={Boolean(diffPath)}
          deploymentId={deploymentId}
          relPath={diffPath}
          onClose={() => setDiffModalPath(null)}
          onSaved={refreshStatus}
          onNotify={onNotify}
        />
      )}
    </div>
  )
}

/* Backward-compatible string[] wrapper */
export function SharedDirsEditor({
  value,
  onChange,
  disabled = false,
  compact = false,
}: {
  value: string[]
  onChange: (next: string[]) => void
  disabled?: boolean
  compact?: boolean
}) {
  const rules = useMemo(
    () => normalizeSharedDirs(value || []).map((p) => ({ path: p, mode: 'seed_once' as SharedPathMode })),
    [value],
  )
  return (
    <SharedPathsEditor
      value={rules}
      onChange={(next) => onChange(next.map((r) => r.path))}
      disabled={disabled}
      compact={compact}
    />
  )
}
