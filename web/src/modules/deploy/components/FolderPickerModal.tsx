import { useEffect, useState } from 'react'
import { Folder, File, ArrowUp, FolderOpen, X, Check } from 'lucide-react'
import { api } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import type { FSEntry } from '../../../types'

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

  if (!open) return null

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/70 p-4 backdrop-blur-sm">
      <div className="flex max-h-[82vh] w-full max-w-2xl flex-col overflow-hidden rounded-xl border border-slate-700/80 bg-slate-900 shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-800 px-5 py-3.5">
          <div className="flex items-center gap-2 font-medium text-slate-100">
            <FolderOpen className="h-4 w-4 text-indigo-400" />
            <span>{title}</span>
          </div>
          <div className="flex items-center gap-2">
            {!allowFile && (
              <button
                type="button"
                onClick={openNativeFinder}
                className="rounded-lg border border-indigo-500/40 bg-indigo-500/15 px-3 py-1.5 text-xs font-medium text-indigo-300 transition hover:bg-indigo-500/25"
              >
                唤起 macOS Finder 选择
              </button>
            )}
            <button type="button" onClick={onClose} className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-200">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        <div className="flex items-center gap-2 border-b border-slate-800 bg-slate-950/50 px-4 py-2.5">
          <button
            type="button"
            disabled={!parent}
            onClick={() => parent && loadDir(parent)}
            className="rounded-lg border border-slate-700 bg-slate-800 p-1.5 text-slate-300 hover:bg-slate-700 disabled:opacity-40"
            title="上级目录"
          >
            <ArrowUp className="h-4 w-4" />
          </button>
          <input
            value={manualPath}
            onChange={(e) => setManualPath(e.target.value)}
            onKeyDown={(e) => e.key === 'Enter' && loadDir(manualPath)}
            className="flex-1 rounded-lg border border-slate-700 bg-slate-900 px-3 py-1.5 font-mono text-xs text-slate-200 focus:border-indigo-500 focus:outline-none"
            placeholder="输入本机路径回车跳转..."
          />
          <button
            type="button"
            onClick={() => loadDir(manualPath)}
            className="rounded-lg bg-slate-800 px-3 py-1.5 text-xs text-slate-200 hover:bg-slate-700"
          >
            跳转
          </button>
        </div>

        {error && <div className="bg-rose-500/10 px-4 py-2 text-xs text-rose-300">{error}</div>}

        <div className="flex-1 overflow-y-auto p-2">
          {loading ? (
            <div className="py-12 text-center text-sm text-slate-400">正在读取本机目录...</div>
          ) : entries.length === 0 ? (
            <div className="py-12 text-center text-sm text-slate-500">当前目录为空</div>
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
                    item.is_dir || allowFile ? 'hover:bg-slate-800/80' : 'opacity-45'
                  }`}
                >
                  <div className="flex items-center gap-2.5 truncate">
                    {item.is_dir ? (
                      <Folder className="h-4 w-4 shrink-0 text-amber-400" />
                    ) : (
                      <File className="h-4 w-4 shrink-0 text-slate-400" />
                    )}
                    <span className="truncate text-slate-200">{item.name}</span>
                  </div>
                  {item.is_dir && (
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation()
                        onSelect(item.path)
                        onClose()
                      }}
                      className="rounded border border-slate-700 bg-slate-800/90 px-2 py-0.5 text-xs text-slate-300 hover:border-indigo-500 hover:text-indigo-300"
                    >
                      选此目录
                    </button>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>

        <div className="flex items-center justify-between border-t border-slate-800 bg-slate-950/60 px-5 py-3">
          <span className="truncate font-mono text-xs text-slate-400">当前：{current}</span>
          <div className="flex gap-2">
            <button type="button" onClick={onClose} className="rounded-lg px-3 py-1.5 text-xs text-slate-400 hover:bg-slate-800">
              取消
            </button>
            <button
              type="button"
              onClick={() => {
                onSelect(current)
                onClose()
              }}
              className="flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 py-1.5 text-xs font-medium text-white hover:bg-indigo-500"
            >
              <Check className="h-3.5 w-3.5" />
              选择当前目录
            </button>
          </div>
        </div>
      </div>
    </div>
  )
}
