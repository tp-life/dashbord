import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ChevronRight, Download, Edit3, FileCode2, FileText, Folder, FolderPlus, Home, Link2, Loader2, RefreshCw, Save, Trash2, Upload, X } from 'lucide-react'
import { api, AUTH_LOST_EVENT, formatBytes, formatTime } from '../../../api'
import type { ConfirmState } from '../../../components/ConfirmModal'
import { useEscape } from '../../../hooks/useEscape'
import type { Host, SFTPEntry, SFTPListResult, SFTPReadResult } from '../../../types'
import { Pill, SearchField, Tag } from '../../../ui/kit'
import { ModalShell } from '../../../ui/modal'

interface UploadProgressState {
  fileCount: number
  label: string
  loaded: number
  total: number
  percent: number
  speedBps: number
}

export function SFTPTab({
  host,
  onRequestConfirm,
  onNotify,
}: {
  host: Host
  onRequestConfirm: (s: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const [curPath, setCurPath] = useState('')
  const [pathInput, setPathInput] = useState('')
  const [homePath, setHomePath] = useState('')
  const [entries, setEntries] = useState<SFTPEntry[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [search, setSearch] = useState('')
  const [dragging, setDragging] = useState(false)
  const dragDepthRef = useRef(0)
  const [uploading, setUploading] = useState(false)
  const [uploadProg, setUploadProg] = useState<UploadProgressState | null>(null)
  const uploadXhrRef = useRef<XMLHttpRequest | null>(null)
  const fileInputRef = useRef<HTMLInputElement | null>(null)

  // Mkdir / Rename inline prompts
  const [mkdirOpen, setMkdirOpen] = useState(false)
  const [mkdirName, setMkdirName] = useState('')
  const [renaming, setRenaming] = useState<SFTPEntry | null>(null)
  const [renameVal, setRenameVal] = useState('')

  // Text editor state
  const [editor, setEditor] = useState<(SFTPReadResult & { draft: string; backup: boolean }) | null>(null)
  const [editorLoading, setEditorLoading] = useState(false)
  const [editorSaving, setEditorSaving] = useState(false)

  const requestCloseEditor = useCallback(() => {
    if (!editor) return
    if (editor.draft !== editor.content) {
      onRequestConfirm({
        title: `放弃未保存的修改 · ${editor.name}`,
        description: '当前文件内容尚未保存，关闭后修改将丢失。确定放弃并关闭吗？',
        confirmLabel: '放弃修改',
        danger: true,
        onConfirm: () => setEditor(null),
      })
      return
    }
    setEditor(null)
  }, [editor, onRequestConfirm])

  useEscape(Boolean(editor), requestCloseEditor)

  const loadDir = useCallback(
    async (targetPath = '') => {
      setLoading(true)
      setError('')
      try {
        const q = targetPath ? `?path=${encodeURIComponent(targetPath)}` : ''
        const res = await api<SFTPListResult>(`/api/hosts/${host.id}/sftp/list${q}`)
        setCurPath(res.path)
        setPathInput(res.path)
        setHomePath(res.home)
        setEntries(res.entries || [])
      } catch (e: any) {
        setError(e.message || '读取远端目录失败')
      } finally {
        setLoading(false)
      }
    },
    [host.id],
  )

  useEffect(() => {
    loadDir('')
  }, [loadDir])

  useEffect(() => {
    return () => {
      uploadXhrRef.current?.abort()
    }
  }, [])

  const openEditor = async (entry: SFTPEntry) => {
    setEditorLoading(true)
    try {
      const res = await api<SFTPReadResult>(
        `/api/hosts/${host.id}/sftp/read?path=${encodeURIComponent(entry.path)}`,
      )
      setEditor({ ...res, draft: res.content, backup: true })
    } catch (e: any) {
      onNotify(e.message || '无法在线打开该文件', true)
    } finally {
      setEditorLoading(false)
    }
  }

  const saveEditor = useCallback(async () => {
    if (!editor) return
    setEditorSaving(true)
    try {
      const res = await api<{ ok: boolean; backed_up: boolean }>(`/api/hosts/${host.id}/sftp/write`, {
        method: 'PUT',
        body: JSON.stringify({
          path: editor.path,
          content: editor.draft,
          backup: editor.backup,
        }),
      })
      setEditor((prev) => (prev ? { ...prev, content: prev.draft } : null))
      onNotify(res.backed_up ? `已保存 ${editor.name}（原文件已备份为 .bak）` : `已保存 ${editor.name}`)
      loadDir(curPath)
    } catch (e: any) {
      onNotify(e.message || '保存失败', true)
    } finally {
      setEditorSaving(false)
    }
  }, [editor, host.id, curPath, loadDir, onNotify])

  // Cmd/Ctrl+S inside editor
  useEffect(() => {
    if (!editor) return
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 's') {
        e.preventDefault()
        saveEditor()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [editor, saveEditor])

  const cancelUpload = () => {
    uploadXhrRef.current?.abort()
  }

  const uploadFiles = async (files: FileList | File[]) => {
    const arr = Array.from(files)
    if (arr.length === 0) return
    const targetDir = curPath || homePath || '/'
    const totalBytes = arr.reduce((acc, f) => acc + (f.size || 0), 0)
    const label = arr.length === 1 ? arr[0].name : `${arr[0].name} 等 ${arr.length} 个文件`

    setUploading(true)
    setUploadProg({
      fileCount: arr.length,
      label,
      loaded: 0,
      total: totalBytes,
      percent: 0,
      speedBps: 0,
    })

    const startedAt = performance.now()
    try {
      const fd = new FormData()
      fd.append('path', targetDir)
      for (const f of arr) fd.append('file', f)

      const res = await new Promise<{ uploaded: { name: string }[] }>((resolve, reject) => {
        const xhr = new XMLHttpRequest()
        uploadXhrRef.current = xhr
        xhr.open('POST', `/api/hosts/${host.id}/sftp/upload?path=${encodeURIComponent(targetDir)}`)

        xhr.upload.onprogress = (ev) => {
          const total = ev.lengthComputable && ev.total > 0 ? ev.total : totalBytes
          const loaded = ev.loaded
          const elapsedSec = Math.max(0.05, (performance.now() - startedAt) / 1000)
          const speedBps = loaded / elapsedSec
          const percent = total > 0 ? Math.min(99, Math.round((loaded * 100) / total)) : 0
          setUploadProg({
            fileCount: arr.length,
            label,
            loaded,
            total,
            percent,
            speedBps,
          })
        }

        xhr.onload = () => {
          let data: any = null
          try {
            data = xhr.responseText ? JSON.parse(xhr.responseText) : null
          } catch {
            data = { error: xhr.responseText }
          }
          if (xhr.status >= 200 && xhr.status < 300) {
            resolve(data)
            return
          }
          if (xhr.status === 401 && data?.auth_required) {
            window.dispatchEvent(new Event(AUTH_LOST_EVENT))
          }
          reject(new Error(data?.error || `HTTP ${xhr.status}`))
        }

        xhr.onerror = () => reject(new Error('网络中断，上传失败'))
        xhr.onabort = () => reject(Object.assign(new Error('上传已取消'), { aborted: true }))
        xhr.send(fd)
      })

      onNotify(`已上传 ${res.uploaded?.length || arr.length} 个文件至 ${targetDir}`)
      loadDir(curPath)
    } catch (e: any) {
      if (e?.aborted) {
        onNotify('已取消文件上传')
      } else {
        onNotify(e.message || '上传失败', true)
      }
    } finally {
      uploadXhrRef.current = null
      setUploading(false)
      setUploadProg(null)
    }
  }

  const submitMkdir = async (e: React.FormEvent) => {
    e.preventDefault()
    const name = mkdirName.trim()
    if (!name) return
    try {
      await api(`/api/hosts/${host.id}/sftp/mkdir`, {
        method: 'POST',
        body: JSON.stringify({ dir: curPath, name }),
      })
      setMkdirName('')
      setMkdirOpen(false)
      onNotify(`已创建目录 ${name}`)
      loadDir(curPath)
    } catch (err: any) {
      onNotify(err.message || '创建目录失败', true)
    }
  }

  const submitRename = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!renaming) return
    const nextName = renameVal.trim()
    if (!nextName || nextName === renaming.name) {
      setRenaming(null)
      return
    }
    const parentDir = curPath === '/' ? '' : curPath
    const to = `${parentDir}/${nextName}`
    try {
      await api(`/api/hosts/${host.id}/sftp/rename`, {
        method: 'POST',
        body: JSON.stringify({ from: renaming.path, to }),
      })
      setRenaming(null)
      onNotify(`已重命名为 ${nextName}`)
      loadDir(curPath)
    } catch (err: any) {
      onNotify(err.message || '重命名失败', true)
    }
  }

  const deleteEntry = (entry: SFTPEntry) => {
    onRequestConfirm({
      title: `删除${entry.is_dir && !entry.is_symlink ? '目录' : '文件'} · ${entry.name}`,
      description:
        entry.is_dir && !entry.is_symlink
          ? `确定递归删除远端目录「${entry.path}」及其全部子内容吗？此操作不可恢复。`
          : `确定删除远端文件「${entry.path}」吗？此操作不可恢复。`,
      confirmLabel: '确认删除',
      danger: true,
      onConfirm: async () => {
        try {
          await api(`/api/hosts/${host.id}/sftp/delete`, {
            method: 'POST',
            body: JSON.stringify({ path: entry.path, recursive: entry.is_dir && !entry.is_symlink }),
          })
          onNotify(`已删除 ${entry.name}`)
          loadDir(curPath)
        } catch (err: any) {
          onNotify(err.message || '删除失败', true)
        }
      },
    })
  }

  const segments = useMemo(() => {
    if (!curPath || curPath === '/') return []
    const parts = curPath.split('/').filter(Boolean)
    return parts.map((name, idx) => ({
      name,
      path: '/' + parts.slice(0, idx + 1).join('/'),
    }))
  }, [curPath])

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase()
    return entries.filter((e) => !q || e.name.toLowerCase().includes(q))
  }, [entries, search])

  return (
    <div className="space-y-4">
      {/* Toolbar */}
      <div className="flex flex-wrap items-center gap-2">
        <button type="button" onClick={() => loadDir(homePath || '')} className="ui-btn h-8 px-2.5" title="回到家目录">
          <Home className="h-3.5 w-3.5" />
        </button>
        <button type="button" onClick={() => loadDir('/')} className="ui-btn h-8 px-2.5 font-mono" title="根目录 /">
          /
        </button>
        <form
          onSubmit={(e) => {
            e.preventDefault()
            loadDir(pathInput)
          }}
          className="min-w-[200px] flex-1"
        >
          <input
            value={pathInput}
            onChange={(e) => setPathInput(e.target.value)}
            placeholder="/etc/caddy"
            className="ui-input h-8 font-mono text-[12.5px]"
          />
        </form>
        <button type="button" onClick={() => setMkdirOpen((v) => !v)} className="ui-btn h-8">
          <FolderPlus className="h-3.5 w-3.5" /> 新建文件夹
        </button>
        <button
          type="button"
          disabled={uploading}
          onClick={() => fileInputRef.current?.click()}
          className="ui-btn ui-btn-primary h-8"
        >
          {uploading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Upload className="h-3.5 w-3.5" />}
          {uploading && uploadProg ? `上传中 ${uploadProg.percent}%` : '上传文件'}
        </button>
        <input
          ref={fileInputRef}
          type="file"
          multiple
          className="hidden"
          onChange={(e) => {
            if (e.target.files) uploadFiles(e.target.files)
            e.target.value = ''
          }}
        />
        <button type="button" disabled={loading} onClick={() => loadDir(curPath)} className="ui-icon-btn h-8 w-8" title="刷新目录">
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
        </button>
      </div>

      {/* Live Streaming Upload Progress Bar */}
      {uploading && uploadProg && (
        <div className="space-y-2 rounded-xl border border-hairline bg-surface px-4 py-3 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex min-w-0 items-center gap-2">
              <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-tone-info" />
              <span className="truncate font-medium text-ink">正在并发流式上传：{uploadProg.label}</span>
            </div>
            <div className="flex items-center gap-3 font-mono text-[12px] text-muted">
              <span>
                {formatBytes(uploadProg.loaded)}
                {uploadProg.total > 0 ? ` / ${formatBytes(uploadProg.total)}` : ''}
              </span>
              {uploadProg.speedBps > 0 && (
                <span className="text-tone-info">{formatBytes(uploadProg.speedBps)}/s</span>
              )}
              <span className="font-semibold text-ink">{uploadProg.percent}%</span>
              <button
                type="button"
                onClick={cancelUpload}
                className="rounded border border-hairline bg-canvas px-2 py-0.5 font-sans text-[11px] text-tone-error hover:border-hairline-strong"
              >
                取消
              </button>
            </div>
          </div>
          <div className="h-1.5 w-full overflow-hidden rounded-full bg-surface-strong">
            <div
              className="h-full rounded-full bg-primary transition-all duration-150"
              style={{ width: `${Math.max(2, uploadProg.percent)}%` }}
            />
          </div>
        </div>
      )}

      {/* Breadcrumbs + filter */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <nav className="flex flex-wrap items-center gap-1 text-[12px] text-muted" aria-label="路径导航">
          <button type="button" onClick={() => loadDir('/')} className="rounded px-1.5 py-0.5 font-mono hover:bg-surface-strong hover:text-ink">
            /
          </button>
          {segments.map((seg) => (
            <span key={seg.path} className="flex items-center gap-1">
              <ChevronRight className="h-3 w-3 text-muted-soft" />
              <button
                type="button"
                onClick={() => loadDir(seg.path)}
                className="rounded px-1.5 py-0.5 font-mono hover:bg-surface-strong hover:text-ink"
              >
                {seg.name}
              </button>
            </span>
          ))}
        </nav>
        <SearchField value={search} onChange={setSearch} placeholder="过滤当前目录" className="w-48" />
      </div>

      {/* Inline mkdir bar */}
      {mkdirOpen && (
        <form onSubmit={submitMkdir} className="flex items-center gap-2 rounded-xl border border-hairline bg-canvas p-3">
          <FolderPlus className="h-4 w-4 text-muted" />
          <input
            autoFocus
            value={mkdirName}
            onChange={(e) => setMkdirName(e.target.value)}
            placeholder="输入新文件夹名称…"
            className="ui-input h-8 flex-1 text-[13px]"
          />
          <button type="submit" className="ui-btn ui-btn-primary h-8">
            创建
          </button>
          <button type="button" onClick={() => setMkdirOpen(false)} className="ui-btn h-8">
            取消
          </button>
        </form>
      )}

      {error && (
        <div className="rounded-xl border border-hairline border-l-[3px] border-l-tone-error bg-canvas px-4 py-3 text-[13px] text-tone-error">
          {error}
        </div>
      )}

      {/* File list with Drag & Drop Upload */}
      <div
        onDragEnter={(e) => {
          e.preventDefault()
          dragDepthRef.current += 1
          setDragging(true)
        }}
        onDragOver={(e) => {
          e.preventDefault()
        }}
        onDragLeave={() => {
          dragDepthRef.current = Math.max(0, dragDepthRef.current - 1)
          if (dragDepthRef.current === 0) setDragging(false)
        }}
        onDrop={(e) => {
          e.preventDefault()
          dragDepthRef.current = 0
          setDragging(false)
          if (e.dataTransfer.files?.length) uploadFiles(e.dataTransfer.files)
        }}
        className={`ui-card relative overflow-hidden transition-colors ${dragging ? 'ring-2 ring-primary' : ''}`}
      >
        {dragging && (
          <div className="pointer-events-none absolute inset-0 z-10 flex items-center justify-center bg-primary-soft/80 backdrop-blur-xs">
            <div className="flex items-center gap-2 rounded-xl border border-primary/40 bg-canvas px-5 py-3 text-[13px] font-medium text-primary shadow-lg">
              <Upload className="h-4 w-4" /> 松开即可上传至 {curPath}
            </div>
          </div>
        )}

        <div className="overflow-x-auto">
          <table className="ui-table">
            <thead>
              <tr>
                <th>名称</th>
                <th className="w-24">大小</th>
                <th className="w-20">权限</th>
                <th className="w-40">修改时间</th>
                <th className="w-px text-right">操作</th>
              </tr>
            </thead>
            <tbody>
              {curPath && curPath !== '/' && (
                <tr
                  onClick={() => loadDir(curPath.slice(0, curPath.lastIndexOf('/')) || '/')}
                  className="cursor-pointer"
                >
                  <td colSpan={5} className="font-mono text-[12.5px] text-muted">
                    ..（返回上级目录）
                  </td>
                </tr>
              )}
              {loading && entries.length === 0 ? (
                <tr>
                  <td colSpan={5} className="py-12 text-center text-[13px] text-muted">
                    <Loader2 className="mr-1.5 inline h-4 w-4 animate-spin" /> 正在列出目录…
                  </td>
                </tr>
              ) : filtered.length === 0 ? (
                <tr>
                  <td colSpan={5} className="py-12 text-center text-[13px] text-muted">
                    {search ? '没有匹配的文件' : '当前目录为空（可将文件拖拽到此处上传）'}
                  </td>
                </tr>
              ) : (
                filtered.map((entry) => (
                  <tr key={entry.path}>
                    <td>
                      {renaming?.path === entry.path ? (
                        <form onSubmit={submitRename} className="flex items-center gap-1.5">
                          <input
                            autoFocus
                            value={renameVal}
                            onChange={(e) => setRenameVal(e.target.value)}
                            className="ui-input h-7 w-56 font-mono text-[12.5px]"
                          />
                          <button type="submit" className="ui-btn ui-btn-primary h-7 px-2 text-[12px]">
                            确定
                          </button>
                          <button type="button" onClick={() => setRenaming(null)} className="ui-btn h-7 px-2 text-[12px]">
                            取消
                          </button>
                        </form>
                      ) : (
                        <button
                          type="button"
                          onClick={() => (entry.is_dir ? loadDir(entry.path) : openEditor(entry))}
                          className="flex max-w-md items-center gap-2 text-left hover:text-primary"
                        >
                          {entry.is_dir ? (
                            <Folder className="h-4 w-4 shrink-0 text-primary" />
                          ) : entry.is_symlink ? (
                            <Link2 className="h-4 w-4 shrink-0 text-muted" />
                          ) : (
                            <FileText className="h-4 w-4 shrink-0 text-muted" />
                          )}
                          <span className="truncate font-mono text-[12.5px] font-medium text-ink">
                            {entry.name}
                          </span>
                          {entry.is_symlink && <Tag>链接</Tag>}
                        </button>
                      )}
                    </td>
                    <td className="font-mono text-[12px] tabular-nums text-muted">
                      {entry.is_dir ? '—' : formatBytes(entry.size)}
                    </td>
                    <td className="font-mono text-[12px] text-muted">{entry.perm}</td>
                    <td className="whitespace-nowrap text-[12px] text-muted">{formatTime(entry.mod_time)}</td>
                    <td>
                      <div className="flex items-center justify-end gap-1">
                        {!entry.is_dir && (
                          <>
                            <button
                              type="button"
                              disabled={editorLoading}
                              onClick={() => openEditor(entry)}
                              className="ui-icon-btn h-7 w-7"
                              title="在线查看 / 编辑（≤ 2 MB 文本）"
                            >
                              <FileCode2 className="h-3.5 w-3.5" />
                            </button>
                            <a
                              href={`/api/hosts/${host.id}/sftp/download?path=${encodeURIComponent(entry.path)}`}
                              download={entry.name}
                              className="ui-icon-btn h-7 w-7"
                              title="下载文件"
                            >
                              <Download className="h-3.5 w-3.5" />
                            </a>
                          </>
                        )}
                        <button
                          type="button"
                          onClick={() => {
                            setRenaming(entry)
                            setRenameVal(entry.name)
                          }}
                          className="ui-icon-btn h-7 w-7"
                          title="重命名"
                        >
                          <Edit3 className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={() => deleteEntry(entry)}
                          className="ui-icon-btn h-7 w-7 hover:!text-tone-error"
                          title="删除"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Text File Editor Modal */}
      {editor && (
        <ModalShell
          overlayProps={{
            onMouseDown: (e) => {
              if (e.target === e.currentTarget) requestCloseEditor()
            },
          }}
        >
          <div className="flex h-[82vh] w-full max-w-4xl flex-col overflow-hidden rounded-2xl border border-hairline bg-canvas shadow-2xl">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-surface px-5 py-3">
              <div className="min-w-0">
                <div className="flex items-center gap-2">
                  <FileCode2 className="h-4 w-4 shrink-0 text-primary" />
                  <span className="truncate font-mono text-[13.5px] font-semibold text-ink">{editor.path}</span>
                  {editor.draft !== editor.content && <Pill tone="warn">未保存</Pill>}
                </div>
                <div className="mt-0.5 font-mono text-[11.5px] text-muted">
                  权限 {editor.perm} · {formatBytes(new TextEncoder().encode(editor.draft).length)}
                </div>
              </div>
              <div className="flex items-center gap-2">
                <label className="flex cursor-pointer items-center gap-1.5 text-[12px] text-body">
                  <input
                    type="checkbox"
                    checked={editor.backup}
                    onChange={(e) => setEditor((p) => (p ? { ...p, backup: e.target.checked } : null))}
                  />
                  保存前备份 .bak
                </label>
                <button
                  type="button"
                  disabled={editorSaving || editor.draft === editor.content}
                  onClick={saveEditor}
                  className="ui-btn ui-btn-primary h-8"
                >
                  {editorSaving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
                  保存
                </button>
                <button
                  type="button"
                  onClick={requestCloseEditor}
                  className="ui-icon-btn h-8 w-8"
                  aria-label="关闭编辑器"
                >
                  <X className="h-4 w-4" />
                </button>
              </div>
            </div>
            <textarea
              spellCheck={false}
              value={editor.draft}
              onChange={(e) => setEditor((p) => (p ? { ...p, draft: e.target.value } : null))}
              className="min-h-0 flex-1 resize-none bg-canvas p-4 font-mono text-[12.5px] leading-relaxed text-ink outline-none"
            />
          </div>
        </ModalShell>
      )}
    </div>
  )
}

/* =========================== Tab 3: Tools & Extensions =========================== */
