import { useState } from 'react'
import { FolderOpen, Loader2, Search } from 'lucide-react'
import { Dialog, Field } from '../../ui/forms'
import { Notice } from '../../ui/kit'
import { FolderPickerModal } from '../deploy/components/FolderPickerModal'
import { projectsApi, type Candidate, type HubProject } from './api'

const LAST_ROOT = 'dashbord.projects.scanRoot'

/** Scan a directory for git repositories and bring the selected ones under management. */
export function ImportDialog({ onClose, onImported }: { onClose: () => void; onImported: (projects: HubProject[]) => void }) {
  const [root, setRoot] = useState(() => localStorage.getItem(LAST_ROOT) || '~/')
  const [depth, setDepth] = useState(3)
  const [picker, setPicker] = useState(false)
  const [scanning, setScanning] = useState(false)
  const [importing, setImporting] = useState(false)
  const [found, setFound] = useState<{ candidates: Candidate[]; truncated: boolean } | null>(null)
  const [picked, setPicked] = useState<Set<string>>(new Set())
  const [error, setError] = useState('')

  const scan = async (dir = root) => {
    setScanning(true)
    setError('')
    try {
      const res = await projectsApi.scan(dir, depth)
      localStorage.setItem(LAST_ROOT, dir)
      setFound(res)
      setPicked(new Set(res.candidates.filter((c) => !c.project_id).map((c) => c.dir)))
    } catch (e: any) {
      setError(e.message)
      setFound(null)
    } finally {
      setScanning(false)
    }
  }

  const doImport = async () => {
    setImporting(true)
    setError('')
    try {
      const res = await projectsApi.import([...picked])
      const failed = res.filter((r) => r.error)
      if (failed.length) setError(failed.map((f) => `${f.dir}：${f.error}`).join('\n'))
      onImported(res.flatMap((r) => (r.project ? [r.project] : [])))
      if (!failed.length) onClose()
    } catch (e: any) {
      setError(e.message)
    } finally {
      setImporting(false)
    }
  }

  const fresh = found?.candidates.filter((c) => !c.project_id) || []
  const allPicked = fresh.length > 0 && fresh.every((c) => picked.has(c.dir))

  return (
    <>
      <Dialog
        title="导入本地项目"
        description="扫描目录下的 Git 仓库，选择要纳入管理的项目。只会读取仓库信息，不会改动任何文件。"
        onClose={onClose}
        wide
        footer={
          <>
            <button type="button" className="ui-btn" onClick={onClose}>
              取消
            </button>
            <button type="button" className="ui-btn ui-btn-primary" disabled={picked.size === 0 || importing} onClick={doImport}>
              {importing && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              纳入 {picked.size || ''} 个项目
            </button>
          </>
        }
      >
        <div className="flex items-end gap-2">
          <Field label="扫描目录" className="min-w-0 flex-1">
            <div className="flex gap-2">
              <input
                className="ui-input font-mono"
                value={root}
                onChange={(e) => setRoot(e.target.value)}
                onKeyDown={(e) => e.key === 'Enter' && scan()}
                placeholder="~/Work"
              />
              <button type="button" className="ui-btn shrink-0" onClick={() => setPicker(true)} title="选择目录">
                <FolderOpen className="h-3.5 w-3.5" />
              </button>
            </div>
          </Field>
          <Field label="深度">
            <select className="ui-select w-20" value={depth} onChange={(e) => setDepth(Number(e.target.value))}>
              {[1, 2, 3, 4].map((d) => (
                <option key={d} value={d}>
                  {d} 层
                </option>
              ))}
            </select>
          </Field>
          <button type="button" className="ui-btn ui-btn-primary mb-px" disabled={scanning || !root.trim()} onClick={() => scan()}>
            {scanning ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Search className="h-3.5 w-3.5" />}
            扫描
          </button>
        </div>

        {error && <Notice tone="error">{<span className="whitespace-pre-wrap">{error}</span>}</Notice>}

        {found && (
          <div className="overflow-hidden rounded-md border border-hairline">
            <div className="flex items-center justify-between border-b border-hairline-soft bg-surface px-3 py-2 text-[12px] text-muted">
              <label className="flex items-center gap-2">
                <input
                  type="checkbox"
                  checked={allPicked}
                  disabled={fresh.length === 0}
                  onChange={() => setPicked(allPicked ? new Set() : new Set(fresh.map((c) => c.dir)))}
                />
                找到 {found.candidates.length} 个仓库{found.truncated && '（结果过多，只列出前 300 个）'}
              </label>
              <span>已纳管 {found.candidates.length - fresh.length}</span>
            </div>
            <div className="max-h-[46vh] overflow-y-auto">
              {found.candidates.length === 0 && <div className="px-3 py-6 text-center text-[13px] text-muted">没有找到 Git 仓库，可以换个目录或加大深度</div>}
              {found.candidates.map((c) => (
                <label key={c.dir} className={`flex items-center gap-3 border-b border-hairline-soft px-3 py-2 last:border-b-0 ${c.project_id ? 'opacity-60' : 'hover:bg-surface'}`}>
                  <input
                    type="checkbox"
                    disabled={!!c.project_id}
                    checked={!!c.project_id || picked.has(c.dir)}
                    onChange={() =>
                      setPicked((s) => {
                        const n = new Set(s)
                        if (n.has(c.dir)) n.delete(c.dir)
                        else n.add(c.dir)
                        return n
                      })
                    }
                  />
                  <span className="min-w-0 flex-1">
                    <span className="block text-[13px] font-medium text-ink">{c.name}</span>
                    <span className="block truncate font-mono text-[11.5px] text-muted">{c.dir}</span>
                  </span>
                  {c.project_id && <span className="text-[12px] text-muted">已纳管</span>}
                </label>
              ))}
            </div>
          </div>
        )}
      </Dialog>
      <FolderPickerModal
        open={picker}
        initialPath={root}
        title="选择要扫描的目录"
        onClose={() => setPicker(false)}
        onSelect={(p) => {
          setPicker(false)
          setRoot(p)
          scan(p)
        }}
      />
    </>
  )
}
