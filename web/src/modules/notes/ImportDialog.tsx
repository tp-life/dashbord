import { useRef, useState } from 'react'
import { FileArchive, FolderOpen, Loader2 } from 'lucide-react'
import { useShell } from '../../shell/context'
import { Dialog, Field } from '../../ui/forms'
import { noteTitle, openNote, transferApi, type ImportResult, type Note } from './api'

/** Imports Markdown files, a folder or a zip as new pages. */
export function ImportDialog({ notes, onClose, onImported }: { notes: Note[]; onClose: () => void; onImported: () => void }) {
  const { notify } = useShell()
  const [parent, setParent] = useState('')
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<ImportResult | null>(null)
  const filesRef = useRef<HTMLInputElement | null>(null)
  const folderRef = useRef<HTMLInputElement | null>(null)

  const run = async (list: FileList | null) => {
    if (!list?.length) return
    const files = [...list].filter((f) => !(f.webkitRelativePath || f.name).split('/').some((s) => s.startsWith('.')))
    if (files.length > 1 && files.some((f) => /\.zip$/i.test(f.name)) && !files[0].webkitRelativePath) {
      notify('zip 请单独选择，一次一个', true)
      return
    }
    setBusy(true)
    try {
      const r = await transferApi.import(files, parent)
      setResult(r)
      if (r.created) onImported()
    } catch (e: any) {
      notify('导入失败：' + e.message, true)
    } finally {
      setBusy(false)
      if (filesRef.current) filesRef.current.value = ''
      if (folderRef.current) folderRef.current.value = ''
    }
  }

  return (
    <Dialog
      title="导入笔记"
      onClose={onClose}
      footer={
        <>
          {result && result.root_ids.length > 0 && (
            <button
              type="button"
              className="ui-btn"
              onClick={() => {
                openNote(result.root_ids[0])
                onClose()
              }}
            >
              打开导入的页面
            </button>
          )}
          <button type="button" className="ui-btn ui-btn-primary" onClick={onClose} disabled={busy}>
            {result ? '完成' : '取消'}
          </button>
        </>
      }
    >
      {result ? (
        <div className="space-y-3 text-[13px]" role="status">
          <div className="text-ink">
            已新建 {result.created} 个页面，存入 {result.attachments} 个附件。
          </div>
          {result.skipped_total > 0 && (
            <div>
              <div className="mb-1 text-muted">有 {result.skipped_total} 项没有处理：</div>
              <ul className="max-h-56 space-y-1 overflow-y-auto rounded-lg border border-hairline-soft bg-surface p-2 text-[12px]">
                {result.skipped.map((s, i) => (
                  <li key={i} className="break-all">
                    <span className="text-ink">{s.path}</span> <span className="text-muted">{s.reason}</span>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      ) : (
        <div className="space-y-4">
          <Field label="导入到" hint="只新建页面，不会修改已有笔记">
            <select className="ui-select" value={parent} onChange={(e) => setParent(e.target.value)} disabled={busy}>
              <option value="">顶层（没有上级页面）</option>
              {notes
                .filter((n) => !n.locked)
                .map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.icon ? n.icon + ' ' : ''}
                    {noteTitle(n)}
                  </option>
                ))}
            </select>
          </Field>
          <div className="grid gap-2 sm:grid-cols-2">
            <button type="button" className="ui-btn" disabled={busy} onClick={() => filesRef.current?.click()}>
              <FileArchive className="h-3.5 w-3.5" /> 选择 .md 或 zip
            </button>
            <button type="button" className="ui-btn" disabled={busy} onClick={() => folderRef.current?.click()}>
              <FolderOpen className="h-3.5 w-3.5" /> 选择文件夹
            </button>
          </div>
          <p className="text-[12px] leading-relaxed text-muted">
            文件夹会变成父页面，引用的图片和附件一起存入，文件之间的链接（含 [[双链]]）改为笔记链接。一次最多 512 MB、5000 个文件。
          </p>
          {busy && (
            <div className="flex items-center gap-2 text-[12px] text-muted" role="status">
              <Loader2 className="h-3.5 w-3.5 animate-spin" /> 正在导入…
            </div>
          )}
          <input ref={filesRef} type="file" multiple hidden accept=".md,.markdown,.zip" aria-label="选择 Markdown 或 zip 文件" onChange={(e) => void run(e.target.files)} />
          <input ref={folderRef} type="file" multiple hidden aria-label="选择文件夹" {...({ webkitdirectory: '' } as object)} onChange={(e) => void run(e.target.files)} />
        </div>
      )}
    </Dialog>
  )
}
