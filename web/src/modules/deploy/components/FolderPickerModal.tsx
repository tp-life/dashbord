import { useEffect, useState, useRef } from 'react'
import { createPortal } from 'react-dom'
import { Folder, File, ArrowUp, FolderOpen, X, Check } from 'lucide-react'
import { api } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import type { FSEntry } from '../../../types'
import { useFocusTrap } from '../../../ui/modal'

// The native chooser opens on the machine running dashbord: offer it only when that is a Mac and the
// panel is viewed on that same machine (otherwise it errors, or pops up on a screen nobody is watching).
const viewedLocally = ['localhost', '127.0.0.1', '[::1]', '::1'].includes(window.location.hostname)
let serverIsMac: Promise<boolean> | null = null
function nativePickerAvailable(): Promise<boolean> {
  if (!viewedLocally) return Promise.resolve(false)
  serverIsMac ??= api<{ os: string }>('/api/local/capabilities').then((c) => c.os === 'darwin', () => false)
  return serverIsMac
}

interface Props {
  open: boolean
  initialPath?: string
  allowFile?: boolean
  title?: string
  onSelect: (path: string) => void
  onClose: () => void
}

export function FolderPickerModal({ open, initialPath, allowFile = false, title = '选择本机目录', onSelect, onClose }: Props) {
  const [current, setCurrent] = useState('')
  const [parent, setParent] = useState('')
  const [entries, setEntries] = useState<FSEntry[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [manualPath, setManualPath] = useState('')

  useEscape(open, onClose)

  const loadDir = async (dirPath: string) => {
    setLoading(true)
    setError('')
    try {
      const q = dirPath ? `?path=${encodeURIComponent(dirPath)}` : ''
      const res = await api<{ current: string; parent: string; entries: FSEntry[] }>(`/api/fs/list${q}`)
      setCurrent(res.current)
      setManualPath(res.current)
      setParent(res.parent)
      setEntries(res.entries)
    } catch (e: any) {
      setError(e.message)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    if (open) {
      loadDir(initialPath || '')
    }
  }, [open, initialPath])

  const [nativePicker, setNativePicker] = useState(false)
  useEffect(() => {
    if (open) nativePickerAvailable().then(setNativePicker)
  }, [open])

  const openNativeFinder = async () => {
    try {
      const res = await api<{ cancelled: boolean; path: string }>('/api/fs/pick-dir', { method: 'POST' })
      if (!res.cancelled && res.path) {
        onSelect(res.path)
        onClose()
      }
    } catch (e: any) {
      setError(e.message)
    }
  }

  const layerRef = useRef<HTMLDivElement | null>(null)
  useFocusTrap(layerRef, open)
  if (!open) return null

  return createPortal(
    <div
      ref={layerRef}
      className="ui-overlay fixed inset-0 z-[60] flex items-center justify-center p-4"
      onMouseDown={(e) => e.target === e.currentTarget && onClose()}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={title}
        className="flex max-h-[82vh] w-full max-w-2xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl"
      >
        <div className="flex items-center justify-between border-b border-hairline-soft px-5 py-3.5">
          <div className="flex items-center gap-2 font-medium text-ink">
            <FolderOpen className="h-4 w-4 text-tone-info" />
            <span>{title}</span>
          </div>
          <div className="flex items-center gap-2">
            {!allowFile && nativePicker && (
              <button
                type="button"
                onClick={openNativeFinder}
                className="rounded-lg border border-hairline bg-tone-info-soft px-3 py-1.5 text-xs font-medium text-tone-info transition hover:bg-primary-hover/25"
              >
                唤起 macOS Finder 选择
              </button>
            )}
            <button type="button" onClick={onClose} className="rounded-lg p-1 text-muted hover:bg-surface-strong hover:text-ink" aria-label="关闭">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        <div className="flex items-center gap-2 border-b border-hairline-soft bg-surface px-4 py-2.5">
          <button
            type="button"
            disabled={!parent}
            onClick={() => parent && loadDir(parent)}
            className="rounded-lg border border-hairline bg-surface-strong p-1.5 text-body hover:bg-surface-strong disabled:opacity-40"
            title="上级目录"
          >
            <ArrowUp className="h-4 w-4" />
          </button>
          <input
            value={manualPath}
            onChange={(e) => setManualPath(e.target.value)}
            onKeyDown={(e) => e.key === 'Enter' && loadDir(manualPath)}
            className="flex-1 rounded-lg border border-hairline bg-canvas px-3 py-1.5 font-mono text-xs text-ink focus:border-hairline-strong focus:outline-none"
            placeholder="输入本机路径回车跳转..."
          />
          <button
            type="button"
            onClick={() => loadDir(manualPath)}
            className="rounded-lg bg-surface-strong px-3 py-1.5 text-xs text-ink hover:bg-surface-strong"
          >
            跳转
          </button>
        </div>

        {error && <div className="bg-tone-error-soft px-4 py-2 text-xs text-tone-error">{error}</div>}

        <div className="flex-1 overflow-y-auto p-2">
          {loading ? (
            <div className="py-12 text-center text-sm text-muted">正在读取本机目录...</div>
          ) : entries.length === 0 ? (
            <div className="py-12 text-center text-sm text-muted">当前目录为空</div>
          ) : (
            <div className="space-y-0.5">
              {entries.map((item) => (
                <div
                  key={item.path}
                  onDoubleClick={() => (item.is_dir ? loadDir(item.path) : allowFile && (onSelect(item.path), onClose()))}
                  onClick={() => {
                    if (item.is_dir) loadDir(item.path)
                    else if (allowFile) {
                      onSelect(item.path)
                      onClose()
                    }
                  }}
                  className={`flex cursor-pointer items-center justify-between rounded-lg px-3 py-2 text-sm transition ${
                    item.is_dir || allowFile ? 'hover:bg-surface-strong' : 'opacity-45'
                  }`}
                >
                  <div className="flex items-center gap-2.5 truncate">
                    {item.is_dir ? (
                      <Folder className="h-4 w-4 shrink-0 text-tone-warn" />
                    ) : (
                      <File className="h-4 w-4 shrink-0 text-muted" />
                    )}
                    <span className="truncate text-ink">{item.name}</span>
                  </div>
                  {item.is_dir ? (
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation()
                        onSelect(item.path)
                        onClose()
                      }}
                      className="rounded border border-hairline bg-surface-strong px-2 py-0.5 text-xs text-body hover:border-hairline-strong hover:text-tone-info"
                    >
                      选此目录
                    </button>
                  ) : allowFile ? (
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation()
                        onSelect(item.path)
                        onClose()
                      }}
                      className="rounded border border-hairline bg-surface-strong px-2 py-0.5 text-xs text-body hover:border-hairline-strong hover:text-tone-info"
                    >
                      选此文件
                    </button>
                  ) : null}
                </div>
              ))}
            </div>
          )}
        </div>

        <div className="flex items-center justify-between border-t border-hairline-soft bg-surface px-5 py-3">
          <span className="truncate font-mono text-xs text-muted">当前：{current}</span>
          <div className="flex gap-2">
            <button type="button" onClick={onClose} className="rounded-lg px-3 py-1.5 text-xs text-muted hover:bg-surface-strong">
              取消
            </button>
            <button
              type="button"
              onClick={() => {
                onSelect(current)
                onClose()
              }}
              className="ui-btn ui-btn-primary"
            >
              <Check className="h-3.5 w-3.5" />
              选择当前目录
            </button>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}
