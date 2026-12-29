import { useCallback, useEffect, useRef, useState } from 'react'
import {
  ChevronUp,
  Download,
  Edit3,
  FilePlus,
  FileText,
  Folder,
  FolderPlus,
  Home,
  Loader2,
  RefreshCw,
  Save,
  Search,
  Terminal,
  Trash2,
  Upload,
  X,
} from 'lucide-react'
import { RA_BASE, raApi } from './api'
import { authLostEvent, Dialog, formatBytes, Notice, useShell } from './runtime'
import type { SFTPEntry, SFTPReadResult } from './types'

interface SftpPanelProps {
  sessionId: string
  onOpenTerminalInDir?: (cwd: string) => void
}

/**
 * 远程访问 SFTP 文件面板：
 * 支持目录浏览、递归搜索、多文件拖放上传（进度条 + 取消并清理临时文件）、下载、
 * 新建目录、重命名、删除、带版本冲突检测（409）的在线文本编辑，以及从当前目录打开新终端。
 */
export function SftpPanel({ sessionId, onOpenTerminalInDir }: SftpPanelProps) {
  const { notify, confirm } = useShell()
  const [curPath, setCurPath] = useState('')
  const [pathInput, setPathInput] = useState('')
  const [parentPath, setParentPath] = useState('')
  const [homePath, setHomePath] = useState('')
  const [entries, setEntries] = useState<SFTPEntry[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')

  // 递归搜索
  const [searchQuery, setSearchQuery] = useState('')
  const [searching, setSearching] = useState(false)
  const [searchResults, setSearchResults] = useState<SFTPEntry[] | null>(null)
  const [searchTruncated, setSearchTruncated] = useState(false)

  // 上传与下载（均支持进度条与取消）
  const [dragging, setDragging] = useState(false)
  const [uploading, setUploading] = useState(false)
  const [uploadProgress, setUploadProgress] = useState<{ label: string; pct: number } | null>(null)
  const uploadXhrRef = useRef<XMLHttpRequest | null>(null)
  const downloadXhrRef = useRef<XMLHttpRequest | null>(null)
  const [downloadProgress, setDownloadProgress] = useState<{ label: string; pct: number } | null>(null)
  const fileInputRef = useRef<HTMLInputElement | null>(null)

  // 新建目录 / 新建文件 / 重命名 / 文本编辑
  const [mkdirName, setMkdirName] = useState('')
  const [mkdirOpen, setMkdirOpen] = useState(false)
  const [newFileOpen, setNewFileOpen] = useState(false)
  const [newFileName, setNewFileName] = useState('')
  const [renaming, setRenaming] = useState<SFTPEntry | null>(null)
  const [renameTo, setRenameTo] = useState('')
  const [editor, setEditor] = useState<(SFTPReadResult & { draft: string; backup: boolean; conflict?: string }) | null>(null)
  const [savingEditor, setSavingEditor] = useState(false)

  const loadDir = useCallback(
    async (dir = '') => {
      setLoading(true)
      setError('')
      setSearchResults(null)
      try {
        const res = await raApi.filesList(sessionId, dir)
        setCurPath(res.path)
        setPathInput(res.path)
        setParentPath(res.parent || '')
        setHomePath(res.home || '')
        setEntries(res.entries || [])
      } catch (e: any) {
        setError(e.message || '读取远端目录失败（不会影响当前终端会话）')
      } finally {
        setLoading(false)
      }
    },
    [sessionId],
  )

  useEffect(() => {
    void loadDir('')
    const onAuthLost = () => {
      uploadXhrRef.current?.abort()
      downloadXhrRef.current?.abort()
      setEntries([])
      setSearchResults(null)
      setEditor(null)
      setCurPath('')
      setPathInput('')
      setUploading(false)
      setUploadProgress(null)
      setDownloadProgress(null)
    }
    const evName = authLostEvent()
    window.addEventListener(evName, onAuthLost)
    return () => {
      window.removeEventListener(evName, onAuthLost)
      uploadXhrRef.current?.abort()
      downloadXhrRef.current?.abort()
    }
  }, [loadDir])

  const runSearch = async () => {
    if (!searchQuery.trim()) {
      setSearchResults(null)
      return
    }
    setSearching(true)
    try {
      const res = await raApi.filesSearch(sessionId, curPath || homePath, searchQuery.trim())
      setSearchResults(res.entries || [])
      setSearchTruncated(Boolean(res.truncated))
    } catch (e: any) {
      notify(e.message || '文件搜索失败', true)
    } finally {
      setSearching(false)
    }
  }

  const uploadFiles = (files: FileList | File[]) => {
    const arr = Array.from(files)
    if (arr.length === 0) return
    const fd = new FormData()
    fd.append('path', curPath || homePath)
    for (const f of arr) fd.append('files', f, f.name)

    const xhr = new XMLHttpRequest()
    uploadXhrRef.current = xhr
    setUploading(true)
    setUploadProgress({ label: arr.length === 1 ? arr[0].name : `${arr.length} 个文件`, pct: 0 })

    xhr.open('POST', `${RA_BASE}/sessions/${encodeURIComponent(sessionId)}/files/upload?path=${encodeURIComponent(curPath || homePath)}`)
    xhr.withCredentials = true
    xhr.upload.onprogress = (ev) => {
      if (ev.lengthComputable && ev.total > 0) {
        setUploadProgress({
          label: arr.length === 1 ? arr[0].name : `${arr.length} 个文件`,
          pct: Math.round((ev.loaded / ev.total) * 100),
        })
      }
    }
    xhr.onload = () => {
      setUploading(false)
      setUploadProgress(null)
      uploadXhrRef.current = null
      if (xhr.status >= 200 && xhr.status < 300) {
        notify(`上传完成（${arr.length} 个文件）`)
        void loadDir(curPath)
      } else {
        try {
          const parsed = JSON.parse(xhr.responseText)
          notify(parsed.error || '上传失败', true)
        } catch {
          notify(`上传失败 (${xhr.status})`, true)
        }
      }
    }
    xhr.onerror = () => {
      setUploading(false)
      setUploadProgress(null)
      uploadXhrRef.current = null
      notify('网络异常导致上传中断', true)
    }
    xhr.onabort = () => {
      setUploading(false)
      setUploadProgress(null)
      uploadXhrRef.current = null
      notify('已取消上传并清理远端临时文件')
      void loadDir(curPath)
    }
    xhr.send(fd)
  }

  const openEditor = async (entry: SFTPEntry) => {
    try {
      const res = await raApi.filesRead(sessionId, entry.path)
      setEditor({ ...res, draft: res.content, backup: true })
    } catch (e: any) {
      notify(e.message || '无法在线打开该文件', true)
    }
  }

  const saveEditor = async (forceOverwrite = false) => {
    if (!editor) return
    setSavingEditor(true)
    try {
      const res = await raApi.filesWrite(sessionId, {
        path: editor.path,
        content: editor.draft,
        backup: editor.backup,
        expected_version: forceOverwrite ? '' : editor.version,
      })
      setEditor((prev) => (prev ? { ...prev, content: prev.draft, version: res.version, conflict: undefined } : null))
      notify(res.backed_up ? `已保存 ${editor.name}（已备份 .bak）` : `已保存 ${editor.name}`)
      void loadDir(curPath)
    } catch (e: any) {
      const msg = e.message || '保存失败'
      if (msg.includes('外部修改') || msg.includes('冲突')) {
        setEditor((prev) => (prev ? { ...prev, conflict: msg } : null))
      }
      notify(msg, true)
    } finally {
      setSavingEditor(false)
    }
  }

  const createDir = async () => {
    if (!mkdirName.trim()) return
    try {
      await raApi.filesMkdir(sessionId, curPath || homePath, mkdirName.trim())
      setMkdirName('')
      setMkdirOpen(false)
      void loadDir(curPath)
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const doRename = async () => {
    if (!renaming || !renameTo.trim()) return
    const dir = renaming.path.slice(0, renaming.path.lastIndexOf('/')) || '/'
    const target = renameTo.startsWith('/') ? renameTo.trim() : `${dir === '/' ? '' : dir}/${renameTo.trim()}`
    try {
      await raApi.filesRename(sessionId, renaming.path, target)
      setRenaming(null)
      void loadDir(curPath)
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const doDelete = (entry: SFTPEntry) => {
    confirm({
      title: `删除${entry.is_dir ? '目录' : '文件'} · ${entry.name}`,
      description: `确定删除远端路径 ${entry.path} 吗？此操作不可撤销。`,
      confirmLabel: entry.is_dir ? '递归删除' : '删除',
      danger: true,
      onConfirm: async () => {
        try {
          await raApi.filesDelete(sessionId, entry.path, entry.is_dir)
          void loadDir(curPath)
        } catch (e: any) {
          notify(e.message, true)
        }
      },
    })
  }

  const displayList = searchResults ?? entries

  return (
    <div
      className={`flex h-full min-h-0 flex-col text-[12px] ${dragging ? 'ring-2 ring-inset ring-primary' : ''}`}
      onDragOver={(e) => {
        e.preventDefault()
        setDragging(true)
      }}
      onDragLeave={() => setDragging(false)}
      onDrop={(e) => {
        e.preventDefault()
        setDragging(false)
        if (e.dataTransfer.files?.length) uploadFiles(e.dataTransfer.files)
      }}
    >
      {/* 路径导航栏 */}
      <div className="flex shrink-0 items-center gap-1 border-b border-hairline-soft p-2">
        <button type="button" onClick={() => void loadDir(homePath)} className="ui-icon-btn h-6 w-6" title="家目录">
          <Home className="h-3.5 w-3.5" />
        </button>
        <button
          type="button"
          disabled={!parentPath}
          onClick={() => parentPath && void loadDir(parentPath)}
          className="ui-icon-btn h-6 w-6 disabled:opacity-40"
          title="上级目录"
        >
          <ChevronUp className="h-3.5 w-3.5" />
        </button>
        <form
          className="min-w-0 flex-1"
          onSubmit={(e) => {
            e.preventDefault()
            void loadDir(pathInput)
          }}
        >
          <input
            value={pathInput}
            onChange={(e) => setPathInput(e.target.value)}
            className="ui-input-sm w-full font-mono text-[11.5px]"
            placeholder="/path/to/dir"
          />
        </form>
        <button type="button" onClick={() => void loadDir(curPath)} className="ui-icon-btn h-6 w-6" title="刷新">
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
        </button>
      </div>

      {/* 操作与搜索条 */}
      <div className="flex shrink-0 flex-wrap items-center gap-1 border-b border-hairline-soft px-2 py-1.5">
        <input
          ref={fileInputRef}
          type="file"
          multiple
          className="hidden"
          onChange={(e) => {
            if (e.target.files?.length) uploadFiles(e.target.files)
            e.target.value = ''
          }}
        />
        <button type="button" onClick={() => fileInputRef.current?.click()} className="ui-btn h-6 px-2 text-[11px]">
          <Upload className="h-3 w-3" /> 上传
        </button>
        <button type="button" onClick={() => setNewFileOpen(true)} className="ui-btn h-6 px-2 text-[11px]">
          <FilePlus className="h-3 w-3" /> 新建文件
        </button>
        <button type="button" onClick={() => setMkdirOpen(true)} className="ui-btn h-6 px-2 text-[11px]">
          <FolderPlus className="h-3 w-3" /> 新建目录
        </button>
        {onOpenTerminalInDir && curPath && (
          <button
            type="button"
            onClick={() => onOpenTerminalInDir(curPath)}
            className="ui-btn h-6 px-2 text-[11px]"
            title="从当前目录新建第二个终端"
          >
            <Terminal className="h-3 w-3" /> 此处开终端
          </button>
        )}
        <form
          className="ml-auto flex items-center gap-1"
          onSubmit={(e) => {
            e.preventDefault()
            void runSearch()
          }}
        >
          <input
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
            placeholder="搜索文件名..."
            className="ui-input-sm w-28 text-[11px]"
          />
          <button type="submit" disabled={searching} className="ui-icon-btn h-6 w-6" title="递归搜索">
            {searching ? <Loader2 className="h-3 w-3 animate-spin" /> : <Search className="h-3 w-3" />}
          </button>
          {searchResults && (
            <button
              type="button"
              onClick={() => {
                setSearchQuery('')
                setSearchResults(null)
              }}
              className="ui-icon-btn h-6 w-6"
              title="清除搜索"
            >
              <X className="h-3 w-3" />
            </button>
          )}
        </form>
      </div>

      {/* 上传进度与取消 */}
      {uploading && uploadProgress && (
        <div className="flex shrink-0 items-center gap-2 border-b border-hairline-soft bg-tone-info-soft px-2.5 py-1.5 text-[11px] text-tone-info">
          <Loader2 className="h-3.5 w-3.5 animate-spin shrink-0" />
          <span className="truncate flex-1">
            上传 {uploadProgress.label} ({uploadProgress.pct}%)
          </span>
          <button
            type="button"
            onClick={() => uploadXhrRef.current?.abort()}
            className="rounded bg-canvas px-1.5 py-0.5 text-tone-error hover:bg-surface-strong"
          >
            取消
          </button>
        </div>
      )}

      {error && (
        <div className="p-2">
          <Notice tone="warn">{error}</Notice>
        </div>
      )}

      {searchResults && (
        <div className="flex shrink-0 items-center justify-between bg-surface-sunken px-2.5 py-1 text-[11px] text-muted">
          <span>
            搜索命中 {searchResults.length} 项{searchTruncated ? '（结果已截断）' : ''}
          </span>
          <button type="button" onClick={() => setSearchResults(null)} className="text-primary hover:underline">
            返回目录
          </button>
        </div>
      )}

      {/* 文件列表 */}
      <div className="min-h-0 flex-1 overflow-y-auto divide-y divide-hairline-soft">
        {loading && displayList.length === 0 ? (
          <div className="flex items-center justify-center gap-2 py-8 text-muted">
            <Loader2 className="h-4 w-4 animate-spin" /> 读取中...
          </div>
        ) : displayList.length === 0 ? (
          <div className="py-8 text-center text-muted">空目录（可直接拖放文件到此处上传）</div>
        ) : (
          displayList.map((entry) => (
            <div key={entry.path} className="group flex items-center gap-2 px-2.5 py-1.5 hover:bg-surface-strong/60">
              <button
                type="button"
                onClick={() => (entry.is_dir ? void loadDir(entry.path) : void openEditor(entry))}
                className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
              >
                {entry.is_dir ? (
                  <Folder className="h-3.5 w-3.5 shrink-0 text-amber-500" />
                ) : (
                  <FileText className="h-3.5 w-3.5 shrink-0 text-muted" />
                )}
                <span className="truncate text-ink">{entry.name}</span>
              </button>
              <span className="shrink-0 font-mono text-[10.5px] text-muted">
                {entry.is_dir ? entry.perm : formatBytes(entry.size)}
              </span>
              <div className="flex shrink-0 items-center gap-0.5 opacity-0 group-hover:opacity-100">
                {!entry.is_dir && (
                  <>
                    <button
                      type="button"
                      onClick={() => void openEditor(entry)}
                      className="rounded p-0.5 text-muted hover:text-ink"
                      title="在线编辑"
                    >
                      <Edit3 className="h-3 w-3" />
                    </button>
                    <button
                      type="button"
                      onClick={() => {
                        const xhr = new XMLHttpRequest()
                        downloadXhrRef.current = xhr
                        setDownloadProgress({ label: `下载 ${entry.name}`, pct: 0 })
                        xhr.open('GET', `${RA_BASE}/sessions/${encodeURIComponent(sessionId)}/files/download?path=${encodeURIComponent(entry.path)}`)
                        xhr.responseType = 'blob'
                        xhr.withCredentials = true
                        xhr.onprogress = (ev) => {
                          const total = ev.lengthComputable && ev.total > 0 ? ev.total : entry.size || 1
                          setDownloadProgress({ label: `下载 ${entry.name}`, pct: Math.min(100, Math.round((ev.loaded / total) * 100)) })
                        }
                        xhr.onload = () => {
                          downloadXhrRef.current = null
                          setDownloadProgress(null)
                          if (xhr.status >= 200 && xhr.status < 300) {
                            const url = URL.createObjectURL(xhr.response)
                            const a = document.createElement('a')
                            a.href = url
                            a.download = entry.name
                            a.click()
                            setTimeout(() => URL.revokeObjectURL(url), 1000)
                          } else {
                            notify('下载失败', true)
                          }
                        }
                        xhr.onerror = () => {
                          downloadXhrRef.current = null
                          setDownloadProgress(null)
                          notify('下载失败', true)
                        }
                        xhr.onabort = () => {
                          downloadXhrRef.current = null
                          setDownloadProgress(null)
                          notify('已取消文件下载')
                        }
                        xhr.send()
                      }}
                      className="rounded p-0.5 text-muted hover:text-ink"
                      title="下载文件（支持进度与取消）"
                    >
                      <Download className="h-3 w-3" />
                    </button>
                  </>
                )}
                <button
                  type="button"
                  onClick={() => {
                    setRenaming(entry)
                    setRenameTo(entry.name)
                  }}
                  className="rounded p-0.5 text-muted hover:text-ink"
                  title="重命名"
                >
                  Aa
                </button>
                <button
                  type="button"
                  onClick={() => doDelete(entry)}
                  className="rounded p-0.5 text-muted hover:text-tone-error"
                  title="删除"
                >
                  <Trash2 className="h-3 w-3" />
                </button>
              </div>
            </div>
          ))
        )}
      </div>

      {downloadProgress && (
        <div className="flex shrink-0 items-center justify-between gap-2 border-t border-hairline-soft bg-surface px-2.5 py-1.5 text-[11px]">
          <span className="truncate text-ink">
            {downloadProgress.label} · {downloadProgress.pct}%
          </span>
          <button type="button" onClick={() => downloadXhrRef.current?.abort()} className="text-tone-error hover:underline">
            取消下载
          </button>
        </div>
      )}

      {/* 新建文件弹窗 */}
      <Dialog
        open={newFileOpen}
        title="新建文件"
        onClose={() => setNewFileOpen(false)}
        footer={
          <>
            <button type="button" onClick={() => setNewFileOpen(false)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button
              type="button"
              onClick={async () => {
                if (!newFileName.trim()) return
                try {
                  await raApi.filesCreate(sessionId, curPath, newFileName.trim(), '')
                  setNewFileName('')
                  setNewFileOpen(false)
                  void loadDir(curPath)
                  notify('已创建文件')
                } catch (e: any) {
                  notify(e.message || '新建文件失败', true)
                }
              }}
              className="ui-btn ui-btn-primary"
            >
              创建
            </button>
          </>
        }
      >
        <input
          value={newFileName}
          onChange={(e) => setNewFileName(e.target.value)}
          placeholder="输入文件名（例如 .env.example）"
          className="ui-input w-full font-mono text-xs"
          autoFocus
        />
      </Dialog>

      {/* 新建目录弹窗 */}
      <Dialog
        open={mkdirOpen}
        title="新建远端目录"
        onClose={() => setMkdirOpen(false)}
        footer={
          <>
            <button type="button" onClick={() => setMkdirOpen(false)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" onClick={() => void createDir()} className="ui-btn ui-btn-primary">
              创建
            </button>
          </>
        }
      >
        <input
          value={mkdirName}
          onChange={(e) => setMkdirName(e.target.value)}
          placeholder="输入目录名"
          className="ui-input w-full"
          autoFocus
        />
      </Dialog>

      {/* 重命名弹窗 */}
      <Dialog
        open={Boolean(renaming)}
        title={`重命名 · ${renaming?.name || ''}`}
        onClose={() => setRenaming(null)}
        footer={
          <>
            <button type="button" onClick={() => setRenaming(null)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" onClick={() => void doRename()} className="ui-btn ui-btn-primary">
              保存
            </button>
          </>
        }
      >
        <input
          value={renameTo}
          onChange={(e) => setRenameTo(e.target.value)}
          className="ui-input w-full font-mono"
          autoFocus
        />
      </Dialog>

      {/* 在线文本编辑器（支持版本冲突检测） */}
      <Dialog
        open={Boolean(editor)}
        wide
        title={`编辑文件 · ${editor?.path || ''}`}
        description={editor ? `权限 ${editor.perm} · 版本 ${editor.version}` : ''}
        onClose={() => setEditor(null)}
        footer={
          <>
            <label className="mr-auto inline-flex cursor-pointer items-center gap-1.5 text-xs text-muted">
              <input
                type="checkbox"
                checked={Boolean(editor?.backup)}
                onChange={(e) => setEditor((prev) => (prev ? { ...prev, backup: e.target.checked } : null))}
              />
              <span>保存前自动备份 .bak</span>
            </label>
            <button type="button" onClick={() => setEditor(null)} className="ui-btn ui-btn-ghost">
              关闭
            </button>
            {editor?.conflict && (
              <button
                type="button"
                disabled={savingEditor}
                onClick={() => void saveEditor(true)}
                className="ui-btn text-tone-warn"
              >
                强制覆盖保存
              </button>
            )}
            <button
              type="button"
              disabled={savingEditor}
              onClick={() => void saveEditor(false)}
              className="ui-btn ui-btn-primary"
            >
              {savingEditor ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
              保存
            </button>
          </>
        }
      >
        <div className="space-y-2">
          {editor?.conflict && <Notice tone="warn">{editor.conflict}</Notice>}
          <textarea
            rows={18}
            value={editor?.draft || ''}
            onChange={(e) => setEditor((prev) => (prev ? { ...prev, draft: e.target.value } : null))}
            className="ui-input w-full font-mono text-xs leading-5"
            spellCheck={false}
          />
        </div>
      </Dialog>
    </div>
  )
}
